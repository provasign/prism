package core

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// An SBOM takes two things from the index: the list of source files,
// which says which languages the repository has, and the Java classpath
// the Java pass recorded. A repository with no Java or Kotlin code and no
// Maven or Gradle build needs neither: its packages come from its build
// files and lockfiles, and the file list from a walk under the index's
// own rules. `prism sbom` then does not build an index first.

// jvmBuildFiles are the build files whose packages come from the classpath
// the index records.
var jvmBuildFiles = map[string]bool{
	"pom.xml": true, "build.gradle": true, "build.gradle.kts": true,
	"settings.gradle": true, "settings.gradle.kts": true,
}

// SBOMSourcesUnindexed lists the files below root the index would read (its skip list, .gitignore and .groveignore), by repo-relative
// path, for SBOMOptions.Sources. ok is false, and the list of no use,
// when the repository has Java or Kotlin code or a Maven or Gradle build:
// its SBOM needs the index.
func SBOMSourcesUnindexed(root string) (files map[string][]string, ok bool) {
	files = map[string][]string{}
	jvm := false
	filter := grove.NewWalkFilter(root)
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && !filter.Enter(p) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !filter.Indexed(p) {
			return nil
		}
		name := d.Name()
		lang, known := depsLanguage[strings.ToLower(filepath.Ext(name))]
		if jvmBuildFiles[name] || (known && (lang[0] == "java" || lang[0] == "kotlin")) {
			jvm = true
			return filepath.SkipAll
		}
		if rel, err := filepath.Rel(root, p); err == nil {
			files[filepath.ToSlash(rel)] = nil
		}
		return nil
	})
	if jvm {
		return nil, false
	}
	return files, true
}

// unindexedCoverage is the language table of a repository read without an
// index: the files are counted; no reference sites are recorded.
func unindexedCoverage(cov []DepsCoverage) {
	for i := range cov {
		cov[i].State = "not-indexed"
		cov[i].Detail = "the packages were read from the build files; prism index records where the code uses them"
	}
}
