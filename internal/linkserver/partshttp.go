package linkserver

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// partsLacking is the audit note of a parts upload that was answered with
// what the server still needs.
const partsLacking = "parts lacking"

// handlePartsQuery answers what the server holds for a branch and which
// parts of a reading it lacks. It takes the right to upload the repository:
// the answer is of use to an upload only.
func (srv *Server) handlePartsQuery(w http.ResponseWriter, r *http.Request, c *call) {
	if !c.p.uploads() {
		reply(w, http.StatusForbidden, map[string]string{"error": fmt.Sprintf("token %q may not upload", c.p.Name)})
		return
	}
	var q PartsQuery
	leave, ok := srv.readPosted(w, r, c, &q)
	if !ok {
		return
	}
	defer leave()
	c.repo = q.Repo
	if !c.p.CanUpload(q.Repo) {
		reply(w, http.StatusForbidden, map[string]string{"error": fmt.Sprintf("token %q may not upload %q", c.p.Name, q.Repo)})
		return
	}
	if q.Repo == "" || len(q.Files) > MaxPartFiles {
		reply(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("parts query needs a repo and names at most %d files", MaxPartFiles)})
		return
	}
	if checkNames(&Bundle{Repo: q.Repo, Ref: q.Ref}) != nil {
		reply(w, http.StatusBadRequest, map[string]string{"error": "parts query names a malformed repo or branch"})
		return
	}
	a, err := srv.store.AskParts(r.Context(), q)
	if errors.Is(err, errBusy) {
		busy(w, err)
		return
	}
	if err != nil {
		srv.storageFailed(w, c, "parts query", err)
		return
	}
	reply(w, http.StatusOK, a)
}

// handleParts stores a commit from the parts the server lacked.
func (srv *Server) handleParts(w http.ResponseWriter, r *http.Request, c *call) {
	if !c.p.uploads() {
		reply(w, http.StatusForbidden, map[string]string{"error": fmt.Sprintf("token %q may not upload", c.p.Name)})
		return
	}
	var u PartsUpload
	leave, ok := srv.readPosted(w, r, c, &u)
	if !ok {
		return
	}
	defer func() {
		u = PartsUpload{}
		leave()
	}()
	c.repo, c.sha = u.Repo, u.SHA
	if !c.p.CanUpload(u.Repo) {
		reply(w, http.StatusForbidden, map[string]string{"error": fmt.Sprintf("token %q may not upload %q", c.p.Name, u.Repo)})
		return
	}
	keepMap := srv.opt.ServiceMap != "" && strings.EqualFold(u.Repo, srv.opt.ServiceMap)
	res, err := srv.store.PutParts(r.Context(), u, keepMap, srv.opt.MaxBundleBytes)
	switch {
	case err == nil:
		if res.Stored == "" {
			c.note = partsLacking // an answer, not an upload
		}
		reply(w, http.StatusOK, res)
	case errors.Is(err, errBranchChanged), errors.Is(err, errOrderRequired):
		reply(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, errPartsTooLarge):
		reply(w, http.StatusRequestEntityTooLarge, map[string]string{"error": (&http.MaxBytesError{Limit: srv.opt.MaxBundleBytes}).Error()})
	case isClientError(err):
		reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, errBusy):
		busy(w, err)
	default:
		srv.storageFailed(w, c, "upload", err)
	}
}
