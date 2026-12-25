package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/core"
)

// savedIndexArgs takes --save and --load, and their values, out of index's
// arguments.
func savedIndexArgs(args []string) (rest []string, save, load string, rc int) {
	for i := 0; i < len(args); i++ {
		name, value, given := strings.Cut(args[i], "=")
		if name != "--save" && name != "--load" {
			rest = append(rest, args[i])
			continue
		}
		if !given {
			if i+1 >= len(args) {
				return nil, "", "", usageError(fmt.Errorf("index: %s needs a value", name))
			}
			i++
			value = args[i]
		}
		if value == "" || strings.HasPrefix(value, "--") {
			return nil, "", "", usageError(fmt.Errorf("index: %s needs a value", name))
		}
		if name == "--save" {
			save = value
		} else {
			load = value
		}
	}
	return rest, save, load, 0
}

// loadSavedIndex starts a checkout from a saved index. Asked for with
// --load it must succeed. From PRISM_INDEX_CACHE it is a help: a first
// index is built in full when there is none, or it does not fit.
func loadSavedIndex(root, load string, rebuild bool) int {
	asked := load != ""
	if asked && rebuild {
		return usageError(errors.New("index: --load and --rebuild are exclusive"))
	}
	if !asked {
		place := os.Getenv("PRISM_INDEX_CACHE")
		if place == "" || rebuild {
			return 0
		}
		load = core.SavedIndexAddress(place, root)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	began := time.Now()
	s, err := core.LoadIndex(ctx, root, load, asked)
	switch {
	case err == nil:
		fmt.Fprintf(os.Stderr, "prism: started from the index of %s@%s, saved %s (%s); indexing what differs\n", s.Repo, shortSHA(s.Head), s.Created, time.Since(began).Round(100*time.Millisecond))
	case errors.Is(err, core.ErrIndexExists):
	case asked:
		fmt.Fprintln(os.Stderr, "index --load:", err)
		return 1
	default:
		fmt.Fprintf(os.Stderr, "prism: no saved index used (%v); building the index here\n", err)
	}
	return 0
}
