package linkserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// An answer is built in memory: what is read, parsed, written out and
// encoded comes to many times its stored size when its records are small.
// Large ones wait for each other, and one past every use is refused, so that
// a small question cannot take the server down.

const (
	// smallAnswer is the stored size up to which an answer does not wait.
	smallAnswer = 256 << 10
	// maxAnswer is the most an answer may read, and the most that folded
	// sites may come to when they are written out for an asker that does not
	// read them folded (Prism before v2.26). It is also what the larger ones
	// may take together.
	maxAnswer = 32 << 20

	answerWait = 30 * time.Second
)

var (
	errAnswerTooLarge = errors.New("the answer is too large")
	errAnswersBusy    = errors.New("the server is busy with other large answers; try again")
)

// storedSize is how much of its keyed object a pick reads for hashes. One
// without a keyed object is read whole, and waits for that (readBundle).
func (p pick) storedSize(hashes []uint64) (size int64) {
	if p.sm == nil || p.sm.tab == nil {
		return 0
	}
	for _, h := range hashes {
		if _, n, ok := p.sm.tab.find(h); ok {
			size += n
		}
	}
	return size
}

// admitAnswer waits until there is room for an answer that reads size. It is
// called once in a request, for all of it: a request that held room and
// asked for more could wait for itself. false: there is none, and the
// request has been told.
func admitAnswer(ctx context.Context, s *Store, size int64) bool {
	switch {
	case size <= smallAnswer:
		return true
	case size > maxAnswer:
		readingOf(ctx).fail(fmt.Errorf("%w: %d MB of places, the limit is %d MB; ask about fewer symbols", errAnswerTooLarge, size>>20, maxAnswer>>20))
		return false
	}
	return admit(ctx, &s.answers, size)
}

// admitExpansion is admitAnswer for folded sites that are to be written out:
// each line becomes a site with the key and the file of its record. It is
// asked with every site in hand, once a request.
func admitExpansion(ctx context.Context, s *Store, repos []RepoSites) bool {
	var lines, size int64
	for i := range repos {
		for j := range repos[i].Sites {
			st := &repos[i].Sites[j]
			if n := int64(len(st.Also)); n > 0 {
				lines += n
				size += n * expandedSize(st)
			}
		}
	}
	switch {
	case size <= smallAnswer:
		return true
	case size > maxAnswer:
		readingOf(ctx).fail(fmt.Errorf("%w for this version of Prism: %d places, %d MB when each is written out, the limit is %d MB; a newer Prism is sent them by file", errAnswerTooLarge, lines, size>>20, maxAnswer>>20))
		return false
	}
	return admit(ctx, &s.expansions, size)
}

// expandedSize is what one line of a folded site takes in an answer.
func expandedSize(st *Site) int64 {
	one := *st
	one.Also, one.Text, one.From = nil, "", ""
	text, _ := plainJSON(one)
	return int64(len(text))
}

// plainJSON is json.Marshal without its escapes for HTML: they make six
// bytes of one in what is mostly source code.
func plainJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

func admit(ctx context.Context, g *gate, weight int64) bool {
	r := readingOf(ctx)
	wait, cancel := context.WithTimeout(ctx, answerWait)
	defer cancel()
	leave, err := g.enter(wait, weight)
	if err != nil {
		r.fail(errAnswersBusy)
		return false
	}
	r.mu.Lock()
	r.leave = append(r.leave, leave)
	r.mu.Unlock()
	return true
}
