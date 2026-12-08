package core

import (
	"os"
	"path/filepath"
	"testing"
)

// The catalog's classification, by symbol: the accuracy fixture for
// capability sites. "" means recorded but not a capability.
func TestClassifyCapability(t *testing.T) {
	for key, want := range map[string]string{
		"go:crypto/md5#Sum":                           CapCrypto,
		"go:crypto/sha256#New":                        CapCrypto,
		"go:crypto/tls#Dial":                          CapTLS,
		"go:crypto/rand#Read":                         CapRandom,
		"go:math/rand#Intn":                           CapRandom,
		"go:os/exec#Command":                          CapExec,
		"go:os/exec#Cmd.Run":                          CapExec,
		"go:syscall#Exec":                             CapExec,
		"go:syscall#Close":                            "",
		"go:syscall#Kill":                             "",
		"go:net/http#Get":                             CapNetwork,
		"go:net/http#Client.Do":                       CapNetwork,
		"go:net#Dial":                                 CapNetwork,
		"go:net/url#Parse":                            "",
		"go:net/netip#ParseAddr":                      "",
		"go:encoding/gob#NewDecoder":                  CapDeserial,
		"go:encoding/gob#NewEncoder":                  "",
		"go:plugin#Open":                              CapDynamic,
		"go:reflect#ValueOf":                          "",
		"go:reflect#DeepEqual":                        "",
		"go:reflect#Value.MethodByName":               CapReflection,
		"go:database/sql#Open":                        CapSQL,
		"jvm:java.security#MessageDigest.getInstance": CapCrypto,
		"jvm:java.security#SecureRandom.SecureRandom": CapRandom,
		"jvm:javax.crypto#Cipher.getInstance":         CapCrypto,
		"jvm:javax.net.ssl#SSLContext.getInstance":    CapTLS,
		"jvm:java.util#Random.nextInt":                CapRandom,
		"jvm:java.lang#Runtime.exec":                  CapExec,
		"jvm:java.lang#Runtime.getRuntime":            "",
		"jvm:java.lang#ProcessBuilder.start":          CapExec,
		"jvm:java.net#URL.openConnection":             CapNetwork,
		"jvm:java.net#URI.create":                     "",
		"jvm:java.net#URLEncoder.encode":              "",
		"jvm:java.io#ObjectInputStream.readObject":    CapDeserial,
		"jvm:java.lang.reflect#Method.invoke":         CapReflection,
		"jvm:java.sql#DriverManager.getConnection":    CapSQL,
		"npm:node:crypto#createHash":                  CapCrypto,
		"npm:node:crypto#randomBytes":                 CapRandom,
		"npm:node:child_process#exec":                 CapExec,
		"npm:node:https#request":                      CapNetwork,
		"npm:node:vm#runInNewContext":                 CapDynamic,
		"npm:node:worker_threads#Worker":              "",
		"py:hashlib#md5":                              CapCrypto,
		"py:hashlib#new":                              CapCrypto,
		"py:secrets#token_hex":                        CapRandom,
		"py:random#randint":                           CapRandom,
		"py:subprocess#run":                           CapExec,
		"py:os#system":                                CapExec,
		"py:urllib.request#urlopen":                   CapNetwork,
		"py:urllib.parse#quote":                       "",
		"py:pickle#loads":                             CapDeserial,
		"py:pickle#dumps":                             "",
		"py:sqlite3#connect":                          CapSQL,
	} {
		r, ok := classifyCapability(key)
		got := ""
		if ok {
			got = r.Category
		}
		if got != want {
			t.Errorf("classify(%s) = %q, want %q", key, got, want)
		}
	}
	if r, _ := classifyCapability("go:crypto/md5#Sum"); !r.Weak || r.Algorithm != "md5" {
		t.Errorf("md5 rule = %+v", r)
	}
	if r, _ := classifyCapability("go:math/rand#Intn"); !r.Weak {
		t.Errorf("math/rand not flagged: %+v", r)
	}
}

func TestCapabilityArgAlgorithm(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "A.java"), []byte("class A {\n  void f() throws Exception {\n    MessageDigest md = MessageDigest.getInstance(\"MD5\");\n    Cipher c = Cipher.getInstance( \"AES/GCM/NoPadding\" );\n    Cipher e = Cipher.getInstance(\"AES/ECB/PKCS5Padding\");\n    MessageDigest x = MessageDigest.getInstance(alg);\n  }\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := map[string][]string{}
	for _, c := range []struct {
		line, col int
		key, want string
		weak      bool
	}{
		{3, 38, "jvm:java.security#MessageDigest.getInstance", "md5", true},
		{4, 23, "jvm:javax.crypto#Cipher.getInstance", "aes/gcm/nopadding", false},
		{5, 23, "jvm:javax.crypto#Cipher.getInstance", "aes/ecb/pkcs5padding", true},
		{6, 37, "jvm:java.security#MessageDigest.getInstance", "", false},
	} {
		got := capabilityArgAlgorithm(root, "A.java", c.line, c.col, c.key, cache)
		if got != c.want || (got != "" && weakAlgorithm(got) != c.weak) {
			t.Errorf("line %d: algorithm %q weak %v, want %q %v", c.line, got, weakAlgorithm(got), c.want, c.weak)
		}
	}
	if weakAlgorithm("DESede") || !weakAlgorithm("SHA-1") || weakAlgorithm("SHA-256") {
		t.Error("weakAlgorithm misjudges DESede, SHA-1 or SHA-256")
	}
}
