// Package sourceread gives lines of one file of another repository, as they
// are at one commit: from a checkout on this machine that has the commit, or
// from the repository's host with the access the developer has there. A link
// server has no part in it.
package sourceread

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/policy"
	"github.com/provasign/prism/v2/internal/sensitive"
)

const (
	MaxLines = 400
	maxOut   = 40_000  // bytes of all lines of an answer
	maxLine  = 2_000   // bytes of one line
	maxFile  = 4 << 20 // bytes of a file that is read
	maxDepth = 40      // folders
)

// Why there are no lines. The text of the error says more.
var (
	ErrUsage    = errors.New("not a request")
	ErrNotOn    = errors.New("reading from this host is not turned on")
	ErrNoAccess = errors.New("the source is not available")
	ErrNoCommit = errors.New("no such commit")
	ErrNoFile   = errors.New("no such file")
	ErrHeld     = errors.New("not shown")
)

// Request names the lines. With From 0 it is the start of the file.
type Request struct {
	Repo, SHA, File string
	From, To        int
}

// Answer has the lines From to To of the file, of Lines in all.
type Answer struct {
	Repo  string `json:"repo"`
	SHA   string `json:"sha"`
	File  string `json:"file"`
	From  int    `json:"from"`
	To    int    `json:"to"`
	Lines int    `json:"lines"`
	Text  string `json:"text"`
	// Next is where the lines that were asked for go on, 0 when all are here.
	Next int `json:"next,omitempty"`
	// Redacted and Withheld count tokens replaced and lines left out by the
	// secret check.
	Redacted int `json:"redacted,omitempty"`
	Withheld int `json:"withheld,omitempty"`
	// Source is "local" or the host the file came from; FileBytes is what was
	// read there for it.
	Source    string `json:"source"`
	FileBytes int    `json:"fileBytes"`
}

// Options say where to look.
type Options struct {
	// Dirs are checkouts on this machine.
	Dirs []string
	// Hosts are the hosts that may be asked: a repository's host as Prism
	// names it, and the address it stands for.
	Hosts map[string]string
	// Client and Token are for tests.
	Client *http.Client
	Token  func(ctx context.Context, host string) string
}

// entry is what a commit has at a path.
type entry struct {
	mode string // as git writes it, "100644"; "" when there is nothing
	oid  string
	size int64
}

func (e entry) isFile() bool { return e.mode == "100644" || e.mode == "100755" || e.mode == "100664" }

// place is a commit, wherever it is.
type place interface {
	// entries says what the commit has at each path, in their order.
	entries(ctx context.Context, paths []string) ([]entry, error)
	blob(ctx context.Context, oid string, size int64) ([]byte, error)
	String() string
}

var (
	fullSHA = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	span    = regexp.MustCompile(`^(\d{1,9})(?:-(\d{1,9}))?$`)
)

// Parse reads "<repository>@<commit>", a file, and "<from>-<to>". The lines
// may also stand after the file, as in what a search prints: a.go:10-20.
func Parse(repoAt, file, lines string) (r Request, err error) {
	repo, sha, _ := strings.Cut(repoAt, "@")
	r = Request{Repo: strings.TrimSuffix(strings.Trim(repo, "/"), ".git"), SHA: strings.ToLower(sha), File: strings.TrimPrefix(file, "./")}
	if lines == "" {
		if i := strings.LastIndexByte(r.File, ':'); i > 0 && span.MatchString(r.File[i+1:]) {
			r.File, lines = r.File[:i], r.File[i+1:]
		}
	}
	if lines != "" {
		m := span.FindStringSubmatch(lines)
		if m == nil {
			return r, fmt.Errorf("%w: lines are <from>-<to>, not %q", ErrUsage, lines)
		}
		r.From, _ = strconv.Atoi(m[1])
		if r.To = r.From; m[2] != "" {
			r.To, _ = strconv.Atoi(m[2])
		}
		if r.From < 1 || r.To < r.From {
			return r, fmt.Errorf("%w: lines are <from>-<to>, counted from 1, not %q", ErrUsage, lines)
		}
	}
	switch {
	case strings.Count(r.Repo, "/") < 1:
		return r, fmt.Errorf("%w: give the whole name of the repository, such as github.com/owner/name@<commit>, not %q", ErrUsage, repo)
	case !fullSHA.MatchString(r.SHA):
		return r, fmt.Errorf("%w: give the whole commit after the repository, %s@<40 characters>, as a search prints it; a branch or a short form can mean another commit tomorrow", ErrUsage, r.Repo)
	}
	return r, checkPath(r.File)
}

func checkPath(file string) error {
	bad := file == "" || len(file) > 1000 || !utf8.ValidString(file) || strings.ContainsAny(file, "\\\x00\n\r") || path.IsAbs(file) || path.Clean(file) != file || strings.Count(file, "/") > maxDepth
	for _, part := range strings.Split(file, "/") {
		bad = bad || part == ".." || part == "." || strings.EqualFold(part, ".git")
	}
	if bad {
		return fmt.Errorf("%w: %q is not the path of a file in a repository", ErrUsage, file)
	}
	return nil
}

// Read gives the lines. Before a file is read, what its repository says at
// that commit about sensitive files is, and so is what every
// checkout of it on this machine says today, whether it has the commit or not.
func Read(ctx context.Context, r Request, o Options) (Answer, error) {
	if err := checkPath(r.File); err != nil {
		return Answer{}, err
	}
	if sensitive.Match(r.File) {
		return Answer{}, held(r.File, "sensitive")
	}
	near := checkoutsOf(ctx, r.Repo, o)
	kept := near.refuse(ctx, r.File)
	if at, ok := near.with(ctx, r.SHA); ok {
		a, err := readAt(ctx, r, at, kept)
		if !errors.Is(err, errIncomplete) {
			return a, err
		}
	}
	if kept != nil {
		return Answer{}, kept // before the host is asked for anything
	}
	at, err := openHost(ctx, r, o)
	if err != nil {
		return Answer{}, err
	}
	return readAt(ctx, r, at, nil)
}

func held(file, what string) error {
	return fmt.Errorf("%w: %s is a %s file", ErrHeld, file, what)
}

// readAt reads from one place. kept is why a checkout keeps the file back, if
// it does: said when it is known that the file is there and that its own
// commit allows it.
func readAt(ctx context.Context, r Request, at place, kept error) (Answer, error) {
	a := Answer{Repo: r.Repo, SHA: r.SHA, File: r.File, Source: at.String()}
	settings := policy.Settings(r.File)
	got, err := at.entries(ctx, append([]string{r.File}, settings...))
	if err != nil {
		return a, err
	}
	file := got[0]
	switch {
	case file.mode == "":
		return a, fmt.Errorf("%w: %s@%s has no %s", ErrNoFile, r.Repo, r.SHA, r.File)
	case strings.TrimLeft(file.mode, "0") == "40000":
		return a, fmt.Errorf("%w: %s is a folder", ErrNoFile, r.File)
	case file.mode == "120000":
		return a, fmt.Errorf("%w: %s is a symbolic link", ErrNoFile, r.File)
	case !file.isFile():
		return a, fmt.Errorf("%w: %s is another repository inside this one", ErrNoFile, r.File)
	}
	if err := allowed(ctx, r.File, at, settings, got[1:]); err != nil {
		return a, err
	}
	if kept != nil {
		return a, kept
	}
	if file.size > maxFile {
		return a, fmt.Errorf("%w: %s has %d bytes, and at most %d are read", ErrHeld, r.File, file.size, maxFile)
	}
	data, err := readBlob(ctx, at, file)
	if err != nil {
		return a, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return a, held(r.File, "binary")
	}
	a.FileBytes = len(data)
	return a, a.cut(r, strings.ToValidUTF8(string(data), "\uFFFD"))
}

// allowed asks the settings of the repository, in every folder from its root
// to that of the file. Settings that are there and cannot be read may forbid
// it.
func allowed(ctx context.Context, file string, at place, settings []string, got []entry) error {
	rules := &policy.Policy{}
	for i := 0; i < len(settings); i += 2 { // the two names of one folder
		var data [2][]byte
		for k := range data {
			e := got[i+k]
			if e.mode == "" {
				continue
			}
			if !e.isFile() || e.size > policy.MaxSettings {
				return fmt.Errorf("%w: the repository has settings that cannot be read, %s", ErrHeld, settings[i+k])
			}
			var err error
			if data[k], err = readBlob(ctx, at, e); err != nil {
				return err
			}
		}
		rules.Add(strings.TrimSuffix(settings[i], path.Base(settings[i])), config.ParseBoth(data[0], data[1]))
	}
	return refused(rules, file)
}

// refused is the error for a file that the settings keep back.
func refused(rules *policy.Policy, file string) error {
	switch {
	case rules.Unclear(file):
		return fmt.Errorf("%w: the repository has settings that may name %s in sensitive_paths, and are written in a way that Prism does not read", ErrHeld, file)
	case rules.Held(file):
		return held(file, "sensitive")
	}
	return nil
}

// readBlob reads one object and makes sure that it is the one.
func readBlob(ctx context.Context, at place, e entry) ([]byte, error) {
	data, err := at.blob(ctx, e.oid, e.size)
	if err != nil {
		return nil, err
	}
	head := fmt.Sprintf("blob %d\x00", len(data))
	var sum string
	if len(e.oid) == 64 {
		h := sha256.Sum256(append([]byte(head), data...))
		sum = hex.EncodeToString(h[:])
	} else {
		h := sha1.Sum(append([]byte(head), data...))
		sum = hex.EncodeToString(h[:])
	}
	if sum != e.oid {
		return nil, fmt.Errorf("%w: what %s sent is not the file of that commit", ErrNoAccess, at)
	}
	return data, nil
}

// cut takes the lines that were asked for, as many as an answer may have.
func (a *Answer) cut(r Request, text string) error {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	a.Lines = len(lines)
	from, to := r.From, r.To
	if from == 0 {
		from, to = 1, len(lines)
	}
	if from > len(lines) {
		return fmt.Errorf("%w: %s has %d lines", ErrNoFile, r.File, len(lines))
	}
	to = min(to, len(lines))
	last := min(to, from+MaxLines-1)
	shown, redacted, withheld := boundary.HideSecrets(r.File, lines, from, last)
	var b strings.Builder
	for i, l := range shown {
		l = strings.TrimSuffix(l, "\r")
		if n := len(l); n > maxLine {
			at := maxLine
			for !utf8.RuneStart(l[at]) {
				at--
			}
			l = fmt.Sprintf("%s [%d more bytes in this line]", l[:at], n-at)
		}
		if i > 0 && b.Len()+len(l)+1 > maxOut {
			last = from + i - 1
			_, redacted, withheld = boundary.HideSecrets(r.File, lines, from, last)
			break
		}
		b.WriteString(l + "\n")
	}
	a.From, a.To, a.Text, a.Redacted, a.Withheld = from, last, b.String(), redacted, withheld
	if last < to {
		a.Next = last + 1
	}
	return nil
}
