package parts

import (
	"os"
	"testing"
)

// Names of settings are not credentials; values next to them still are.
func TestLabels(t *testing.T) {
	for _, tc := range []struct {
		body   string
		unsafe bool
	}{
		{`const SSHAuthPrivateKey = "ssh-privatekey"`, false},
		{`TLSBootstrapToken = "tls-bootstrap-token"`, false},
		{`FlagPassword = "password"`, false},
		{`fileEtcPasswd = "/etc/passwd"`, false},
		{`nodeSecretKey = "csi.storage.k8s.io/node-expand-secret-name"`, false},
		{"import (\n\ttoken \"k8s.io/kubernetes/pkg/serviceaccount\"\n)", false},
		{`import clienttoken "example.org/client/v1beta1/token"`, false},
		{`authInfo.Token = "REDACTED"`, false},
		{"// The server requires Bearer authentication. Use another client.", false},
		{`adminPassword = "admin"`, true},
		{`rootPassword = "root"`, true},
		{`dbPassword = "password"`, true},
		{`dbPassword = "secret"`, true},
		{`sshPrivateKey = "hunter2horse9"`, true},
		{`token = "k8s.io/Ab3dE5fG7hJ9"`, true},
		{`token = "api.example.org/9f8e7d6c5b4a39281706"`, true},
		{`password = "/Tr0ub4dor&3"`, true},
		{`flagPassword = "password"; dbPassword = "hunter2horse9"`, true},
		{`FlagToken = "token"; x := "AKIA` + `Z7QX2LMN4PRS6TUV"`, true},
		{`h.Set("Authorization", "Bearer 9f8e7d6c5b4a39281706")`, true},
	} {
		if got := unsafeContent("a.go", []byte(tc.body)); got != tc.unsafe {
			t.Errorf("%s: withheld %v, want %v", tc.body, got, tc.unsafe)
		}
	}
}

// Code is judged by its content, everything else by its name and folder too.
func TestPrivateNames(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	must(t, err)
	defer root.Close()
	rules, err := readExclusions(root)
	must(t, err)
	for name, want := range map[string]bool{
		"pkg/serviceaccount/types.go": false, "core/secret.go": false, "app/kubeconfig.go": false, "web/keystore/Store.java": false,
		"app/credentials.py": true, "app/secrets.go": true, "id_rsa.go": true,
		"pkg/serviceaccount/key.json": true, "secrets/prod.yaml": true, "secrets/notes.md": true, "deploy/secret.yaml": true,
		"kubeconfig": true, "docs/passwords.html": true, "secret": true, "docs/readme.md": false,
	} {
		if got := rules.deny(name, false); got != want {
			t.Errorf("%s: denied %v, want %v", name, got, want)
		}
	}
	for dir, want := range map[string]bool{"pkg/serviceaccount": false, "secrets": false, ".ssh": true, ".aws": true} {
		if got := rules.deny(dir, true); got != want {
			t.Errorf("directory %s: denied %v, want %v", dir, got, want)
		}
	}
}
