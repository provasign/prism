package linkbundle

import (
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/policy"
)

// shownLines is read without the files whose text stays here: the parts
// that look for a line to show get none of them.
func shownLines(may *policy.Policy, read func(string) []string) func(string) []string {
	text := map[string]bool{}
	return func(file string) []string {
		ok, known := text[file]
		if !known {
			ok = may.Text(file)
			text[file] = ok
		}
		if !ok {
			return nil
		}
		return read(file)
	}
}

// textFields says of every text that a bundle can carry whether it is
// taken from what a file says (true), or is what links are made of: a key, a
// name, a kind, a place, an address, or words of Prism's own. A field that
// is added has to be put here, or the tests fail. What is true here,
// withhold takes out for a file that is kept back.
var textFields = map[string]bool{
	"Bundle.Repo": false, "Bundle.SHA": false, "Bundle.Ref": false, "Bundle.Created": false,
	"Package.Dir": false, "Package.Ecosystem": false, "Package.Name": false, "Package.Version": false, "Package.Manifest": false,
	"Require.Manifest": false, "Require.Ecosystem": false, "Require.Name": false, "Require.Version": false,
	"Dependency.Scope": false, "Dependency.Ecosystem": false, "Dependency.Name": false, "Dependency.Version": false, "Dependency.Evidence": false,
	"Dependency.Source": false, "Dependency.Path": false, "Dependency.Note": false,
	"IndexIdentity.Head": false, "IndexIdentity.Ref": false, "IndexIdentity.Built": false, "IndexIdentity.Resolver": false,
	"Coverage.Language": false, "Coverage.State": false, "Coverage.Detail": false,
	"BoundarySummary.Services": false, "BoundaryGap.File": false, "BoundaryGap.Why": false,

	"Site.Key": false, "Site.File": false, "Site.From": false, "Site.Target": false, "Site.Via": false, "Site.Route": false, "Site.Reached": false,
	"Site.Setting": false, "Site.SetIn": false,
	"Site.Text": true,

	"Def.Key": false, "Def.Kind": false, "Def.Name": false, "Def.File": false, "Def.Symbol": false, "Def.Via": false, "Def.Service": false, "Def.Called": false,
	"Def.Signature": true, "Def.Request": true, "Def.Response": true,
	"DefType.Name": true, "DefType.Fields": true,
	// what a route reaches, where a gateway sends it on, which address a
	// setting names: each is a link to another repository
	"Reach.Key": false, "Reach.Target": false, "Reach.File": false, "Reach.Path": false, "Reach.Setting": false, "Reach.SetIn": false,
	"Forward.From": false, "Forward.To": false, "Forward.Methods": false, "Forward.Target": false, "Forward.Hosts": false,
	"SettingValue.Host": false, "SettingValue.Path": false, "SettingValue.Workload": false,
}

// withhold takes out of a finished bundle every text of a file that the
// policy keeps back. That the file declares or uses something, and where,
// stays: without it a change in another repository would miss the file.
// So does what a build file names, its package and what it requires: every
// key of a declaration has the name of the package in it.
func withhold(b *linkserver.Bundle, may *policy.Policy) {
	text := map[string]bool{}
	shown := func(file string) bool {
		ok, known := text[file]
		if !known {
			ok = may.Text(file)
			text[file] = ok
		}
		return ok
	}
	for i := range b.Refs {
		if s := &b.Refs[i]; !shown(s.File) {
			s.Text = ""
		}
	}
	for i := range b.Defs {
		if d := &b.Defs[i]; !shown(d.File) {
			d.Signature, d.Request, d.Response, d.Types, d.MoreTypes = "", "", "", nil, 0
		}
	}
}
