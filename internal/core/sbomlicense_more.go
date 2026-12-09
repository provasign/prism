package core

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// Licenses of Swift packages and CocoaPods, from the copies their tools
// keep in the build unit.

// swift reads a Swift package's license file from the checkout SwiftPM
// made in the unit's .build directory, when its recorded version is the
// dependency's.
func (lr *licenseReader) swift(d grove.ResolvedDependency, unit string) ([]string, string) {
	const absent = "license: the package is not checked out in the unit's .build directory"
	data, err := os.ReadFile(filepath.Join(unit, ".build", "workspace-state.json"))
	if err != nil {
		return nil, absent
	}
	var state struct {
		Object struct {
			Dependencies []struct {
				PackageRef struct {
					Identity string `json:"identity"`
					Location string `json:"location"`
				} `json:"packageRef"`
				State struct {
					CheckoutState struct {
						Version  string `json:"version"`
						Revision string `json:"revision"`
					} `json:"checkoutState"`
				} `json:"state"`
				Subpath string `json:"subpath"`
			} `json:"dependencies"`
		} `json:"object"`
	}
	if json.Unmarshal(data, &state) != nil {
		return nil, absent
	}
	for _, dep := range state.Object.Dependencies {
		cs := dep.State.CheckoutState
		if !strings.EqualFold(dep.PackageRef.Identity, path.Base(d.Name)) || (cs.Version != d.Version && cs.Revision != d.Version) {
			continue
		}
		sub := dep.Subpath
		if sub == "" {
			sub = dep.PackageRef.Identity
		}
		if l, note := licenseFiles(filepath.Join(unit, ".build", "checkouts", sub)); len(l) > 0 || note != "" {
			return l, note
		}
		return nil, "license: the package has no license file"
	}
	return nil, absent
}

// podLicense reads a podspec's license: "license": "MIT", or
// "license": {"type": "MIT", ...}.
func podLicense(spec []byte) []string {
	var v struct {
		License json.RawMessage `json:"license"`
	}
	if json.Unmarshal(spec, &v) != nil {
		return nil
	}
	var s string
	if json.Unmarshal(v.License, &s) == nil && s != "" {
		return []string{s}
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(v.License, &obj) == nil && obj.Type != "" {
		return []string{obj.Type}
	}
	return nil
}

// pod reads a pod's license from the Pods directory `pod install` wrote
// in the unit: the podspec it keeps for a pod from outside the spec
// repository, else the pod's own license file, when the installed
// manifest lists the dependency's version.
func (lr *licenseReader) pod(name, version, unit string) ([]string, string) {
	const absent = "license: the pod is not installed in the unit's Pods directory"
	manifest, err := os.ReadFile(filepath.Join(unit, "Pods", "Manifest.lock"))
	if err != nil {
		return nil, absent
	}
	installed := false
	for _, l := range strings.Split(string(manifest), "\n") {
		t := strings.TrimSpace(l)
		for _, form := range []string{"- " + name + " (" + version + ")", "- " + name + "/"} {
			if strings.HasPrefix(t, form) && (form[len(form)-1] != '/' || strings.Contains(t, "("+version+")")) {
				installed = true
			}
		}
	}
	if !installed {
		return nil, absent
	}
	if spec, err := os.ReadFile(filepath.Join(unit, "Pods", "Local Podspecs", name+".podspec.json")); err == nil {
		if l := podLicense(spec); len(l) > 0 {
			return l, ""
		}
	}
	if l, note := licenseFiles(filepath.Join(unit, "Pods", name)); len(l) > 0 {
		return l, note
	}
	return nil, "license: the pod has no license file"
}
