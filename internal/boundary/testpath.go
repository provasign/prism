package boundary

import (
	"path"
	"regexp"
	"strings"
)

var (
	// testSegment is a directory named for tests (test, tests, __tests__,
	// integration-tests, Catalog.FunctionalTests; not "latest" or
	// "contest"), or for what tests are given: fixtures and mocks.
	testSegment = regexp.MustCompile(`^_*(?:.*[._-])?[Tt]ests?_*$|[a-z]Tests?$|^_*(?:.*[._-])?(?:fixtures?|mocks?|testdata)_*$`)
	// testFile is a source file named for tests the way C#, Java and
	// Kotlin name them: OrderingApiTests.cs, AccountsTest.java.
	testFile = regexp.MustCompile(`[a-z0-9]Tests?\.(?:cs|java|kt)$`)
)

// IsTestPath reports whether a repository's file is a test or belongs to
// one.
func IsTestPath(p string) bool {
	p = strings.ReplaceAll(p, "\\", "/")
	dir, name := path.Split(p)
	for _, seg := range strings.Split(strings.Trim(dir, "/"), "/") {
		if testSegment.MatchString(seg) {
			return true
		}
	}
	base := strings.ToLower(name)
	return strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
		strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py") || base == "conftest.py" || testFile.MatchString(name)
}

// DropTests removes what a test or a fixture serves: a route a test
// registers on an application of its own, a controller kept as sample
// input. No other repository can call it, and a call to the same path is
// to somebody else's. What tests call stays, marked as a test's.
func (r *Result) DropTests() {
	keep := r.Endpoints[:0]
	for _, e := range r.Endpoints {
		file := e.File
		if e.home != "" {
			file = e.home // a document's operation is served where its handler is
		}
		if e.Role == Serves && IsTestPath(file) {
			continue
		}
		keep = append(keep, e)
	}
	r.Endpoints = keep
	forwards := r.Forwards[:0]
	for _, f := range r.Forwards {
		if !IsTestPath(f.File) {
			forwards = append(forwards, f)
		}
	}
	r.Forwards = forwards
	gaps := r.Gaps[:0]
	for _, g := range r.Gaps {
		if !IsTestPath(g.File) {
			gaps = append(gaps, g)
		}
	}
	r.Gaps = gaps
	services := r.Services[:0]
	for _, s := range r.Services {
		if !IsTestPath(s.File) {
			services = append(services, s)
		}
	}
	r.Services = services
}
