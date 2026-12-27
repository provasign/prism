// Package flagiter walks a command's arguments. The prism CLI and
// prism-link-server parse their flags with it, so both report a missing,
// malformed or unknown one the same way.
package flagiter

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Value returns the value after the flag at args[i]. A missing value, an
// empty one, or the next --flag in its place is an error.
func Value(cmd string, args []string, i int) (string, error) {
	if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
		return "", fmt.Errorf("%s: %s requires a value", cmd, args[i])
	}
	return args[i+1], nil
}

// PositiveInt returns the value after args[i] as an integer >= 1.
func PositiveInt(cmd string, args []string, i int) (int, error) {
	v, err := Value(cmd, args, i)
	if err != nil {
		return 0, fmt.Errorf("%s: %s requires a positive integer", cmd, args[i])
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s: %s requires a positive integer, got %q", cmd, args[i], v)
	}
	return n, nil
}

// UsageError prints a flag-value error and returns the usage exit code.
func UsageError(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 2
}

// Unknown reports a flag cmd does not have, names the command that lists
// the ones it has, and returns the usage exit code.
func Unknown(cmd, flag, help string) int {
	fmt.Fprintf(os.Stderr, "%s: unknown flag %q (see %s)\n", cmd, flag, help)
	return 2
}

// Iter walks one command's arguments for its parser: Next stops at each
// flag, collecting positionals on the way, and everything after "--" is
// positional. The value methods are the helpers above applied to the current
// flag, and consume its value, so a parser is a switch on it.Flag with no
// index arithmetic (ENG-03), and the messages stay those of the helpers.
type Iter struct {
	Cmd  string
	Args []string
	I    int
	// Flag is the flag Next stopped at.
	Flag string
	// Pos holds the positional arguments seen so far, in order.
	Pos []string
}

// New returns an Iter before the first of args.
func New(cmd string, args []string) *Iter { return &Iter{Cmd: cmd, Args: args, I: -1} }

// Next advances to the next flag and reports whether there is one.
func (it *Iter) Next() bool {
	for it.I++; it.I < len(it.Args); it.I++ {
		a := it.Args[it.I]
		if a == "--" {
			it.Pos = append(it.Pos, it.Args[it.I+1:]...)
			it.I = len(it.Args)
			return false
		}
		if strings.HasPrefix(a, "-") {
			it.Flag = a
			return true
		}
		it.Pos = append(it.Pos, a)
	}
	return false
}

// Value returns the current flag's value.
func (it *Iter) Value() (string, error) {
	v, err := Value(it.Cmd, it.Args, it.I)
	it.I++
	return v, err
}

// Raw returns the argument after the current flag as written, even
// empty or flag-shaped, and false when there is none. For parsers with their
// own message for a missing value.
func (it *Iter) Raw() (string, bool) {
	if it.I+1 >= len(it.Args) {
		it.I++
		return "", false
	}
	it.I++
	return it.Args[it.I], true
}

// PositiveInt returns the current flag's value as an integer >= 1.
func (it *Iter) PositiveInt() (int, error) {
	n, err := PositiveInt(it.Cmd, it.Args, it.I)
	it.I++
	return n, err
}
