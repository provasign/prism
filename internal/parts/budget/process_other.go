//go:build !linux && (!darwin || !cgo)

package budget

import "errors"

func process(int) (usage, error) {
	return usage{}, errors.New("memory accounting requires Linux or macOS with cgo")
}
