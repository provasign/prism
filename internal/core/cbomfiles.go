package core

import (
	"bytes"
	//lint:ignore SA1019 the CBOM reads DSA keys a repository holds in order to report them
	"crypto/dsa"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"io"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Keys, certificates and keystores a repository holds as files, and the
// TLS and SSH settings its configuration files state. They come from the
// files themselves, not from the index: a certificate is parsed, a key is
// identified by its public part, and a key's secret value is never
// written anywhere.

// CBOMMaterial is one key, certificate, certificate request, parameter
// set or keystore: a file, a PEM block inside a file, or an entry of a
// keystore.
type CBOMMaterial struct {
	Ref string `json:"ref"`
	// Kind: certificate, private-key, public-key, certificate-request,
	// parameters or keystore.
	Kind string `json:"kind"`
	Name string `json:"name"`
	File string `json:"file"`
	// Line: where a PEM block or an SSH key line starts; 0 for a binary
	// file.
	Line int `json:"line,omitempty"`
	// Entry: a keystore entry's alias; In: its keystore's ref.
	Entry string `json:"entry,omitempty"`
	In    string `json:"in,omitempty"`
	Test  bool   `json:"test,omitempty"`
	// Format: PEM, DER, OpenSSH, OpenPGP, JKS, JCEKS, PKCS#12, BKS.
	Format string `json:"format,omitempty"`
	// Algorithm: the key's algorithm and size (RSA-2048, EC-P-256); for a
	// certificate, its subject key's.
	Algorithm string `json:"algorithm,omitempty"`
	Size      int    `json:"size,omitempty"`
	// Encrypted: a private key stored under a password.
	Encrypted bool `json:"encrypted,omitempty"`
	// A certificate's fields.
	Subject            string `json:"subject,omitempty"`
	Issuer             string `json:"issuer,omitempty"`
	Serial             string `json:"serial,omitempty"`
	NotBefore          string `json:"notBefore,omitempty"`
	NotAfter           string `json:"notAfter,omitempty"`
	SignatureAlgorithm string `json:"signatureAlgorithm,omitempty"`
	// Unread: why the contents were not read (a password-protected store).
	Unread string `json:"unread,omitempty"`
	// Quantum: the key's algorithm and quantum computers (cryptoquantum.go).
	Quantum *CryptoQuantum `json:"quantum,omitempty"`
	// AlgorithmRef, SignatureRef: the bom-refs of the algorithm assets.
	AlgorithmRef string `json:"algorithmRef,omitempty"`
	SignatureRef string `json:"signatureRef,omitempty"`

	key, sig CryptoAsset
}

// CBOMSetting is one cryptography setting a configuration file states.
type CBOMSetting struct {
	File  string `json:"file"`
	Line  int    `json:"line"`
	Kind  string `json:"kind"` // openssl, java.security, nginx, apache, ssh
	Key   string `json:"key"`
	Value string `json:"value"`
	Test  bool   `json:"test,omitempty"`
	// Rules: the cipher-string keywords it enables whose suites depend on
	// the OpenSSL version and are not listed ("HIGH", "EECDH+HIGH").
	Rules []string `json:"rules,omitempty"`

	assets []CryptoAsset
}

const (
	cbomTextFileCap  = 1 << 20  // a text file read for PEM blocks or settings
	cbomStoreFileCap = 32 << 20 // a keystore
)

// cbomMaterialExts: extensions whose files are read as binary key
// material when they hold no PEM block.
var cbomDERExts = map[string]bool{".der": true, ".cer": true, ".crt": true, ".cert": true, ".key": true, ".p8": true, ".pk8": true}

var cbomStoreExts = map[string]bool{".jks": true, ".jceks": true, ".keystore": true, ".truststore": true, ".ks": true,
	".p12": true, ".pfx": true, ".pkcs12": true, ".bks": true}

// cbomOpaqueExts: files that hold no key material worth a read: media,
// archives, compiled output.
var cbomOpaqueExts = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Fields(`.png .jpg .jpeg .gif .webp .ico .bmp .tiff .svg .mp3 .mp4 .mov .avi .wav .ogg .webm .pdf
.zip .gz .tgz .bz2 .xz .zst .7z .rar .tar .jar .war .ear .class .o .a .so .dylib .dll .exe .wasm .pyc .woff .woff2 .ttf .otf .eot
.map .min.js .lock .sum .db .sqlite .bin .dat .parquet .npy .pb .onnx`) {
		m[e] = true
	}
	return m
}()

// cbomTestPath reports a path under test code or test data.
func cbomTestPath(p string) bool {
	if isTestFilePath(p) {
		return true
	}
	l := "/" + strings.ToLower(filepath.ToSlash(p))
	for _, d := range []string{"/testdata/", "/fixtures/", "/fixture/", "/test-data/", "/testing/", "/examples/", "/example/", "/samples/"} {
		if strings.Contains(l, d) {
			return true
		}
	}
	return false
}

// cbomRepoFiles lists the repository's files: what git tracks or would
// track; every file outside tool and dependency directories when the
// directory is no git work tree.
func cbomRepoFiles(root string) []string {
	if out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output(); err == nil {
		var files []string
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" {
				files = append(files, f)
			}
		}
		sort.Strings(files)
		return files
	}
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		if d.IsDir() {
			if scopeWalkSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil && (d.Type().IsRegular() || d.Type()&fs.ModeSymlink != 0) {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	return files
}

// cbomScanFile reads one file for key material and settings.
func cbomScanFile(root *os.Root, rel string, noTests bool, skipped *string) ([]CBOMMaterial, []CBOMSetting, []cbomNamed) {
	test := cbomTestPath(rel)
	if test && noTests {
		return nil, nil, nil
	}
	base := strings.ToLower(path.Base(rel))
	ext := path.Ext(base)
	if cbomOpaqueExts[ext] || strings.HasSuffix(base, ".min.js") {
		return nil, nil, nil
	}
	full := filepath.FromSlash(rel)
	info, err := root.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		*skipped = "unavailable or non-regular"
		return nil, nil, nil
	}
	limit := int64(cbomTextFileCap)
	if cbomStoreExts[ext] {
		limit = cbomStoreFileCap
	}
	if info.Size() == 0 {
		return nil, nil, nil
	}
	if info.Size() > limit {
		*skipped = "over size limit"
		return nil, nil, nil
	}
	f, err := root.Open(full)
	if err != nil {
		*skipped = "unreadable"
		return nil, nil, nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		*skipped = "unreadable or over size limit"
		return nil, nil, nil
	}
	var found []CBOMMaterial
	switch {
	case bytes.Contains(data, []byte("-----BEGIN ")):
		found = cbomPEMBlocks(rel, data)
	case cbomStoreExts[ext]:
		found = cbomKeystore(rel, data)
	case cbomDERExts[ext]:
		if m, ok := cbomDER(rel, data); ok {
			found = []CBOMMaterial{m}
		}
	}
	if ext == ".pub" || base == "authorized_keys" || len(found) == 0 && bytes.HasPrefix(data, []byte("ssh-")) {
		found = append(found, cbomSSHPublicKeys(rel, data)...)
	}
	for i := range found {
		found[i].Test = test
	}
	sets := append(cbomSettings(rel, base, data), cbomConfigSuites(rel, base, data)...)
	for i := range sets {
		sets[i].Test = test
	}
	named := cbomSuiteData(cbomSourceSuites(rel, ext, data), data, test)
	named = append(named, cbomCommandNames(rel, base, ext, data)...)
	if !test {
		// A name in a test's strings is test data (an expected value, a
		// case's label), not an algorithm the code is set to use; what a
		// test calls is still read from the index.
		named = append(named, cbomSuiteData(cbomAlgorithmNames(rel, ext, data), data, test)...)
	}
	for i := range named {
		named[i].Test = test
	}
	return found, sets, named
}

// scanScopedFiles reads only the paths selected by the caller.
func scanScopedFiles(root string, noTests bool, files []string, skips map[string]int) ([]CBOMMaterial, []CBOMSetting, []cbomNamed) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		skips["root unavailable"]++
		return nil, nil, nil
	}
	defer dir.Close()
	type found struct {
		skipped string
		mats    []CBOMMaterial
		sets    []CBOMSetting
		named   []cbomNamed
	}
	// Each file is read on its own; the results keep the files' order.
	results := make([]found, len(files))
	var wg sync.WaitGroup
	next := make(chan int)
	for w := 0; w < min(runtime.GOMAXPROCS(0), 16); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				results[i].mats, results[i].sets, results[i].named = cbomScanFile(dir, files[i], noTests, &results[i].skipped)
			}
		}()
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()
	var mats []CBOMMaterial
	var sets []CBOMSetting
	var named []cbomNamed
	for i, r := range results {
		if r.skipped != "" {
			if cbomTestPath(files[i]) {
				r.skipped += " in test or example paths"
			}
			skips[r.skipped]++
		}
		mats = append(mats, r.mats...)
		sets = append(sets, r.sets...)
		named = append(named, r.named...)
	}
	sort.SliceStable(mats, func(i, j int) bool {
		a, b := mats[i], mats[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return false // a keystore's entries keep the store's order
	})
	seen := map[string]int{}
	store := ""
	for i := range mats {
		m := &mats[i]
		ref := "crypto/" + m.Kind + "/" + m.File
		if m.Line > 0 {
			ref += ":" + strconv.Itoa(m.Line)
		}
		if m.Entry != "" {
			ref += "#" + m.Entry
		}
		seen[ref]++
		if n := seen[ref]; n > 1 {
			ref += "#" + strconv.Itoa(n)
		}
		m.Ref = ref
		switch {
		case m.Kind == "keystore":
			store = ref
		case m.Entry != "":
			m.In = store
		}
	}
	return mats, sets, named
}

var rePEMBegin = regexp.MustCompile(`-----BEGIN ([A-Z0-9 .]+)-----`)

const pemMaxLines = 4000

// cbomPEMBlocks reads the PEM blocks of a file, wherever they start: a block
// inside YAML or a string is indented or quoted, one in JSON is a single line
// with its line ends written "\n" (a cloud service account's private_key),
// and each line is read without what surrounds the base64.
func cbomPEMBlocks(rel string, data []byte) []CBOMMaterial {
	var out []CBOMMaterial
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		rest := lines[i]
		for {
			at := rePEMBegin.FindStringSubmatchIndex(rest)
			if at == nil {
				break
			}
			kind := rest[at[2]:at[3]]
			rest = rest[at[1]:]
			end := "-----END " + kind + "-----"
			if body, after, ok := strings.Cut(rest, end); ok {
				if mat, ok := cbomPEMText(rel, i+1, kind, pemEscapes.Replace(body)); ok {
					out = append(out, mat)
				}
				rest = after
				continue
			}
			body := []string{pemBodyLine(rest)}
			j := i + 1
			for ; j < len(lines) && j-i < pemMaxLines; j++ {
				if strings.Contains(lines[j], end) || strings.Contains(lines[j], "-----BEGIN ") {
					break
				}
				body = append(body, pemBodyLine(lines[j]))
			}
			if j < len(lines) && strings.Contains(lines[j], end) {
				if mat, ok := cbomPEMText(rel, i+1, kind, strings.Join(body, "\n")); ok {
					out = append(out, mat)
					i = j
				}
			}
			break // with no end line the text names a block, it does not hold one
		}
	}
	return out
}

// pemEscapes undoes a string literal's line ends: `\n`, and `\\n` where the
// JSON is itself inside a string.
var pemEscapes = strings.NewReplacer(`\\r`, "", `\\n`, "\n", `\r`, "", `\n`, "\n", `\/`, "/", `\u002b`, "+", `\u002B`, "+", `\u003d`, "=", `\u003D`, "=")

// cbomPEMText reads one block from the text between its markers.
func cbomPEMText(rel string, line int, kind, body string) (CBOMMaterial, bool) {
	if strings.HasPrefix(kind, "PGP ") {
		return cbomPGPBlock(rel, line, kind)
	}
	block, _ := pem.Decode([]byte("-----BEGIN " + kind + "-----\n" + strings.TrimSpace(body) + "\n-----END " + kind + "-----\n"))
	if block == nil {
		return CBOMMaterial{}, false
	}
	if mat, ok := cbomPEMBlock(rel, line, block); ok {
		return mat, true
	}
	return cbomUnparsedPEM(rel, line, block)
}

// cbomUnparsedPEM lists a certificate or key this build cannot parse (a
// negative serial number, which OpenSSL takes and Go does not). It is there,
// so leaving it out would call the inventory whole. A block that is not even
// encoded data is a placeholder.
func cbomUnparsedPEM(rel string, line int, b *pem.Block) (CBOMMaterial, bool) {
	m := CBOMMaterial{File: rel, Line: line, Format: "PEM"}
	switch b.Type {
	case "CERTIFICATE", "TRUSTED CERTIFICATE", "X509 CERTIFICATE":
		m.Kind, m.Name = "certificate", "certificate"
	case "CERTIFICATE REQUEST", "NEW CERTIFICATE REQUEST":
		m.Kind, m.Name = "certificate-request", "certificate request"
	case "PUBLIC KEY", "RSA PUBLIC KEY":
		m.Kind, m.Name = "public-key", "public key"
	case "OPENSSH PRIVATE KEY":
		m.Kind, m.Name, m.Format = "private-key", "private key", "OpenSSH"
	case "DH PARAMETERS", "X9.42 DH PARAMETERS":
		m.Kind, m.Name = "parameters", "Diffie-Hellman parameters"
	default:
		return m, false
	}
	var seq asn1.RawValue
	if rest, err := asn1.Unmarshal(b.Bytes, &seq); m.Format == "PEM" && (err != nil || len(rest) > 0 || seq.Tag != asn1.TagSequence) {
		return m, false
	}
	m.Unread = "this build cannot parse it, so its algorithm is not known"
	return m, true
}

// pemBodyLine is a line of a PEM block without what a string literal
// puts around it: quotes, a trailing "\n", a comma, a concatenation sign.
// A "+" that is part of the base64 stays.
func pemBodyLine(l string) string {
	t := strings.TrimSpace(l)
	for _, suffix := range []string{`" +`, `' +`, `"+`, `'+`} {
		if strings.HasSuffix(t, suffix) {
			t = strings.TrimSpace(strings.TrimSuffix(t, "+"))
			break
		}
	}
	t = strings.Trim(t, "\"',")
	t = strings.TrimSuffix(strings.TrimSuffix(t, `\n`), `\`)
	return strings.TrimSpace(t)
}

func cbomPGPBlock(rel string, line int, kind string) (CBOMMaterial, bool) {
	m := CBOMMaterial{File: rel, Line: line, Format: "OpenPGP"}
	switch kind {
	case "PGP PRIVATE KEY BLOCK":
		m.Kind, m.Name = "private-key", "OpenPGP private key"
	case "PGP PUBLIC KEY BLOCK":
		m.Kind, m.Name = "public-key", "OpenPGP public key"
	default:
		return m, false // a message or a signature
	}
	m.Unread = "the key's algorithm is inside the OpenPGP packet, which is not parsed"
	return m, true
}

func cbomPEMBlock(rel string, line int, b *pem.Block) (CBOMMaterial, bool) {
	m := CBOMMaterial{File: rel, Line: line, Format: "PEM"}
	encrypted := strings.Contains(b.Headers["Proc-Type"], "ENCRYPTED")
	switch b.Type {
	case "CERTIFICATE", "TRUSTED CERTIFICATE", "X509 CERTIFICATE":
		if c, err := x509.ParseCertificate(b.Bytes); err == nil {
			cbomCertificate(&m, c)
		} else if !cbomExplicitECCertificate(&m, b.Bytes) {
			return m, false
		}
	case "CERTIFICATE REQUEST", "NEW CERTIFICATE REQUEST":
		r, err := x509.ParseCertificateRequest(b.Bytes)
		if err != nil {
			return m, false
		}
		m.Kind, m.Subject = "certificate-request", r.Subject.String()
		m.Name = "certificate request " + cbomCertName(r.Subject.CommonName, m.Subject)
		cbomPublicKey(&m, r.PublicKey)
		m.SignatureAlgorithm, m.sig = cbomSignature(r.SignatureAlgorithm)
	case "PRIVATE KEY":
		m.Kind = "private-key"
		if k, err := x509.ParsePKCS8PrivateKey(b.Bytes); err == nil {
			cbomPrivateKey(&m, k)
		} else {
			cbomOtherKey(&m, b.Bytes, true)
		}
		if m.Algorithm == "" {
			m.Unread = "a key algorithm this build does not parse"
		}
	case "RSA PRIVATE KEY":
		m.Kind, m.Algorithm, m.key = "private-key", "RSA", algorithm("RSA", "pke")
		if k, err := x509.ParsePKCS1PrivateKey(b.Bytes); err == nil && !encrypted {
			cbomPrivateKey(&m, k)
		}
	case "EC PRIVATE KEY":
		m.Kind, m.Algorithm, m.key = "private-key", "EC", algorithm("EC", "other")
		if k, err := x509.ParseECPrivateKey(b.Bytes); err == nil && !encrypted {
			cbomPrivateKey(&m, k)
		} else if !encrypted {
			cbomExplicitECKey(&m, b.Bytes, true)
		}
	case "DSA PRIVATE KEY":
		m.Kind, m.Algorithm, m.key = "private-key", "DSA", algorithm("DSA", "signature")
	case "ENCRYPTED PRIVATE KEY":
		m.Kind, encrypted = "private-key", true
		m.Unread = "the key is stored under a password; its algorithm is inside"
	case "OPENSSH PRIVATE KEY":
		m.Kind, m.Format = "private-key", "OpenSSH"
		enc, blob, ok := cbomOpenSSHPrivate(b.Bytes)
		if !ok {
			return m, false
		}
		encrypted = enc
		cbomSSHBlob(&m, blob)
	case "PUBLIC KEY":
		m.Kind = "public-key"
		if k, err := x509.ParsePKIXPublicKey(b.Bytes); err == nil {
			cbomPublicKey(&m, k)
		} else if !cbomOtherKey(&m, b.Bytes, false) && !cbomExplicitECKey(&m, b.Bytes, false) {
			return m, false
		}
	case "RSA PUBLIC KEY":
		m.Kind = "public-key"
		k, err := x509.ParsePKCS1PublicKey(b.Bytes)
		if err != nil {
			return m, false
		}
		cbomPublicKey(&m, k)
	case "DH PARAMETERS", "X9.42 DH PARAMETERS":
		m.Kind = "parameters"
		var p struct {
			P, G *big.Int
			Rest asn1.RawValue `asn1:"optional"`
		}
		if _, err := asn1.Unmarshal(b.Bytes, &p); err != nil || p.P == nil {
			return m, false
		}
		m.Size = p.P.BitLen()
		m.key, _ = sized(algorithm("FFDH", "key-agree"), m.Size)
		m.Algorithm = m.key.Name
	default:
		return m, false // a CRL, EC parameters, a PKCS#7 bundle: no key or certificate read from it
	}
	m.Encrypted = encrypted
	if m.Name == "" {
		m.Name = cbomKeyName(m)
	}
	return m, true
}

// cbomKeyName names a key by what is known of it: "RSA-2048 private key".
func cbomKeyName(m CBOMMaterial) string {
	kind := strings.ReplaceAll(m.Kind, "-", " ")
	if m.Kind == "parameters" {
		kind = "parameters"
	}
	if m.Algorithm == "" {
		return kind
	}
	return m.Algorithm + " " + kind
}

func cbomCertName(cn, subject string) string {
	if cn != "" {
		return cn
	}
	if subject != "" {
		return subject
	}
	return "(no subject)"
}

func cbomCertificate(m *CBOMMaterial, c *x509.Certificate) {
	m.Kind = "certificate"
	m.Subject, m.Issuer = c.Subject.String(), c.Issuer.String()
	m.Name = cbomCertName(c.Subject.CommonName, m.Subject)
	if c.SerialNumber != nil {
		m.Serial = c.SerialNumber.Text(16)
	}
	m.NotBefore, m.NotAfter = c.NotBefore.UTC().Format(time.RFC3339), c.NotAfter.UTC().Format(time.RFC3339)
	cbomPublicKey(m, c.PublicKey)
	m.SignatureAlgorithm, m.sig = cbomSignature(c.SignatureAlgorithm)
}

// cbomSignature names a certificate's signature algorithm as the catalog
// names the same algorithm in code.
func cbomSignature(a x509.SignatureAlgorithm) (string, CryptoAsset) {
	jca := map[x509.SignatureAlgorithm]string{
		x509.MD2WithRSA: "MD2withRSA", x509.MD5WithRSA: "MD5withRSA", x509.SHA1WithRSA: "SHA1withRSA",
		x509.SHA256WithRSA: "SHA256withRSA", x509.SHA384WithRSA: "SHA384withRSA", x509.SHA512WithRSA: "SHA512withRSA",
		x509.DSAWithSHA1: "SHA1withDSA", x509.DSAWithSHA256: "SHA256withDSA",
		x509.ECDSAWithSHA1: "SHA1withECDSA", x509.ECDSAWithSHA256: "SHA256withECDSA", x509.ECDSAWithSHA384: "SHA384withECDSA",
		x509.ECDSAWithSHA512: "SHA512withECDSA", x509.PureEd25519: "Ed25519",
	}
	pss := map[x509.SignatureAlgorithm]string{x509.SHA256WithRSAPSS: "SHA-256", x509.SHA384WithRSAPSS: "SHA-384", x509.SHA512WithRSAPSS: "SHA-512"}
	if h, ok := pss[a]; ok {
		return "RSA-PSS-" + h, algorithm("RSA-PSS-"+h, "signature")
	}
	if n, ok := jca[a]; ok {
		if asset, ok := parseJCASignature(n); ok {
			return asset.Name, asset
		}
	}
	return "", CryptoAsset{}
}

func cbomPrivateKey(m *CBOMMaterial, k any) {
	switch k := k.(type) {
	case *rsa.PrivateKey:
		cbomPublicKey(m, &k.PublicKey)
	case *ecdsa.PrivateKey:
		cbomPublicKey(m, &k.PublicKey)
	case ed25519.PrivateKey:
		cbomPublicKey(m, k.Public())
	case *ecdh.PrivateKey:
		cbomPublicKey(m, k.PublicKey())
	}
}

func cbomPublicKey(m *CBOMMaterial, k any) {
	switch k := k.(type) {
	case *rsa.PublicKey:
		m.Size = k.N.BitLen()
		m.key, _ = sized(algorithm("RSA", "pke"), m.Size)
	case *ecdsa.PublicKey:
		m.Size = k.Curve.Params().BitSize
		if a, ok := parseCurve(k.Curve.Params().Name); ok {
			m.key = a
		} else {
			m.key = algorithm("EC", "other")
		}
	case ed25519.PublicKey:
		m.Size, m.key = 256, algorithm("Ed25519", "signature")
	case *ecdh.PublicKey:
		switch k.Curve() {
		case ecdh.X25519():
			m.Size, m.key = 256, CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}
		default:
			m.key = algorithm("ECDH", "key-agree")
		}
	case *dsa.PublicKey:
		m.Size = k.P.BitLen()
		m.key, _ = sized(algorithm("DSA", "signature"), m.Size)
	default:
		return
	}
	m.Algorithm = m.key.Name
}

var (
	oidRSAPSS = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 10}
	oidX448   = asn1.ObjectIdentifier{1, 3, 101, 111}
	oidEd448  = asn1.ObjectIdentifier{1, 3, 101, 113}
)

// cbomOtherKey reads a PKCS #8 private key (private) or a
// SubjectPublicKeyInfo whose algorithm crypto/x509 does not parse: an
// RSASSA-PSS key (an RSA key restricted to PSS), Ed448 or X448.
func cbomOtherKey(m *CBOMMaterial, der []byte, private bool) bool {
	type algID struct {
		Algorithm  asn1.ObjectIdentifier
		Parameters asn1.RawValue `asn1:"optional"`
	}
	var oid asn1.ObjectIdentifier
	var key []byte
	if private {
		var p struct {
			Version int
			Algo    algID
			Key     []byte
			Rest    asn1.RawValue `asn1:"optional,tag:0"`
		}
		if _, err := asn1.Unmarshal(der, &p); err != nil {
			return false
		}
		oid, key = p.Algo.Algorithm, p.Key
	} else {
		var p struct {
			Algo algID
			Key  asn1.BitString
		}
		if _, err := asn1.Unmarshal(der, &p); err != nil {
			return false
		}
		oid, key = p.Algo.Algorithm, p.Key.Bytes
	}
	switch {
	case oid.Equal(oidRSAPSS):
		n := 0
		if private {
			if k, err := x509.ParsePKCS1PrivateKey(key); err == nil {
				n = k.N.BitLen()
			}
		} else if k, err := x509.ParsePKCS1PublicKey(key); err == nil {
			n = k.N.BitLen()
		}
		m.key = CryptoAsset{Type: "algorithm", Name: "RSA-PSS", Primitive: "signature", Padding: "pss"}
		if n > 0 {
			m.Size, m.key.Params = n, strconv.Itoa(n)
			m.key.Name += "-" + m.key.Params
		}
	case oid.Equal(oidEd448):
		m.Size, m.key = 456, algorithm("Ed448", "signature")
	case oid.Equal(oidX448):
		m.Size, m.key = 448, CryptoAsset{Type: "algorithm", Name: "x448", Primitive: "key-agree", Curve: "Curve448"}
	default:
		return false
	}
	m.Algorithm = m.key.Name
	return true
}

// cbomDER reads a binary file as a certificate or a key.
func cbomDER(rel string, data []byte) (CBOMMaterial, bool) {
	m := CBOMMaterial{File: rel, Format: "DER"}
	if len(data) < 2 || data[0] != 0x30 {
		return m, false
	}
	if c, err := x509.ParseCertificate(data); err == nil {
		cbomCertificate(&m, c)
		return m, true
	}
	if cbomExplicitECCertificate(&m, data) {
		return m, true
	}
	if k, err := x509.ParsePKCS8PrivateKey(data); err == nil {
		m.Kind = "private-key"
		cbomPrivateKey(&m, k)
	} else if k, err := x509.ParsePKCS1PrivateKey(data); err == nil {
		m.Kind = "private-key"
		cbomPrivateKey(&m, k)
	} else if k, err := x509.ParseECPrivateKey(data); err == nil {
		m.Kind = "private-key"
		cbomPrivateKey(&m, k)
	} else if k, err := x509.ParsePKIXPublicKey(data); err == nil {
		m.Kind = "public-key"
		cbomPublicKey(&m, k)
	} else if cbomOtherKey(&m, data, true) {
		m.Kind = "private-key"
	} else if cbomOtherKey(&m, data, false) || cbomExplicitECKey(&m, data, false) {
		m.Kind = "public-key"
	} else if cbomExplicitECKey(&m, data, true) {
		m.Kind = "private-key"
	} else if certificateShape(data) {
		m.Kind, m.Name = "certificate", "certificate"
		m.Unread = "this build cannot parse it, so its algorithm is not known"
		return m, true
	} else if encryptedPKCS8(data) {
		m.Kind, m.Encrypted = "private-key", true
		m.Unread = "the key is stored under a password; its algorithm is inside"
	} else {
		return m, false
	}
	m.Name = cbomKeyName(m)
	return m, true
}

// certificateShape recognises an X.509 certificate by its outer structure:
// the signed part opens with an explicit version, which a request and a
// revocation list do not have.
func certificateShape(data []byte) bool {
	var c struct {
		Signed    asn1.RawValue
		Algorithm pkix.AlgorithmIdentifier
		Signature asn1.BitString
	}
	rest, err := asn1.Unmarshal(data, &c)
	return err == nil && len(rest) == 0 && len(c.Signed.Bytes) > 0 && c.Signed.Bytes[0] == 0xa0
}

// encryptedPKCS8 recognises a private key stored under a password: the
// password scheme's identifier (PKCS #5 or #12), then the encrypted bytes.
func encryptedPKCS8(data []byte) bool {
	var p struct {
		Scheme struct {
			ID     asn1.ObjectIdentifier
			Params asn1.RawValue `asn1:"optional"`
		}
		Data []byte
	}
	if rest, err := asn1.Unmarshal(data, &p); err != nil || len(rest) > 0 || len(p.Data) == 0 {
		return false
	}
	id := p.Scheme.ID.String()
	return strings.HasPrefix(id, "1.2.840.113549.1.5.") || strings.HasPrefix(id, "1.2.840.113549.1.12.1.")
}

// sshReader reads the length-prefixed fields of the SSH wire format.
type sshReader struct {
	b  []byte
	ok bool
}

func (r *sshReader) field() []byte {
	if !r.ok || len(r.b) < 4 {
		r.ok = false
		return nil
	}
	n := int(binary.BigEndian.Uint32(r.b))
	if n < 0 || n > len(r.b)-4 {
		r.ok = false
		return nil
	}
	f := r.b[4 : 4+n]
	r.b = r.b[4+n:]
	return f
}

// cbomOpenSSHPrivate reads an OpenSSH private key file's public part:
// whether the key is stored under a cipher, and its public key blob.
func cbomOpenSSHPrivate(data []byte) (encrypted bool, blob []byte, ok bool) {
	const magic = "openssh-key-v1\x00"
	if !bytes.HasPrefix(data, []byte(magic)) {
		return false, nil, false
	}
	r := &sshReader{b: data[len(magic):], ok: true}
	cipher := string(r.field())
	r.field() // kdf name
	r.field() // kdf options
	if !r.ok || len(r.b) < 4 {
		return false, nil, false
	}
	r.b = r.b[4:] // number of keys
	blob = r.field()
	return cipher != "none", blob, r.ok
}

// cbomSSHBlob names a key from its SSH public key blob.
func cbomSSHBlob(m *CBOMMaterial, blob []byte) {
	r := &sshReader{b: blob, ok: true}
	kind := string(r.field())
	bits := func(mpint []byte) int { return new(big.Int).SetBytes(mpint).BitLen() }
	switch {
	case kind == "ssh-rsa":
		r.field() // e
		if n := r.field(); r.ok {
			m.Size = bits(n)
		}
		m.key, _ = sized(algorithm("RSA", "pke"), m.Size)
	case kind == "ssh-dss":
		if p := r.field(); r.ok {
			m.Size = bits(p)
		}
		m.key, _ = sized(algorithm("DSA", "signature"), m.Size)
	case kind == "ssh-ed25519" || kind == "sk-ssh-ed25519@openssh.com":
		m.Size, m.key = 256, algorithm("Ed25519", "signature")
	case strings.HasPrefix(kind, "ecdsa-sha2-") || strings.HasPrefix(kind, "sk-ecdsa-sha2-"):
		curve := strings.TrimSuffix(kind[strings.LastIndex(kind, "-")+1:], "@openssh.com")
		if a, ok := parseCurve(curve); ok {
			m.key = a
		} else {
			m.key = algorithm("EC", "other")
		}
	default:
		return
	}
	m.Algorithm = m.key.Name
}

var reSSHPublicKey = regexp.MustCompile(`^(?:[^#\s]\S*\s+)*?((?:sk-)?(?:ssh-rsa|ssh-dss|ssh-ed25519|ecdsa-sha2-nistp(?:256|384|521))(?:-cert-v01)?(?:@openssh\.com)?)\s+(AAAA[A-Za-z0-9+/=]+)`)

// cbomSSHPublicKeys reads the public keys of an SSH public key file or an
// authorized_keys file, one per line.
func cbomSSHPublicKeys(rel string, data []byte) []CBOMMaterial {
	var out []CBOMMaterial
	for i, l := range strings.Split(string(data), "\n") {
		g := reSSHPublicKey.FindStringSubmatch(strings.TrimSpace(l))
		if g == nil {
			continue
		}
		blob, err := base64.StdEncoding.DecodeString(g[2])
		if err != nil {
			continue
		}
		m := CBOMMaterial{File: rel, Line: i + 1, Kind: "public-key", Format: "OpenSSH"}
		if strings.Contains(g[1], "-cert-v01") {
			// An OpenSSH certificate: its type, a nonce, then the
			// certified key's fields.
			m.Kind, m.Format = "certificate", "OpenSSH certificate"
			r := &sshReader{b: blob, ok: true}
			kind := strings.Replace(string(r.field()), "-cert-v01", "", 1)
			kind = strings.TrimSuffix(kind, "@openssh.com")
			if strings.HasPrefix(kind, "sk-") {
				kind += "@openssh.com"
			}
			r.field() // nonce
			if !r.ok {
				continue
			}
			blob = append(sshString(kind), r.b...)
		}
		cbomSSHBlob(&m, blob)
		if m.Algorithm == "" {
			continue
		}
		m.Name = cbomKeyName(m)
		out = append(out, m)
	}
	return out
}

// cbomKeystore reads a keystore file. A JKS or JCEKS store keeps its
// certificates in the clear, so they are listed; its private keys, and
// the whole of a PKCS#12 or BKS store, are under the store's password and
// are not read.
func cbomKeystore(rel string, data []byte) []CBOMMaterial {
	store := CBOMMaterial{File: rel, Kind: "keystore"}
	if len(data) < 12 {
		return nil
	}
	switch magic := binary.BigEndian.Uint32(data); {
	case magic == 0xFEEDFEED:
		store.Format = "JKS"
	case magic == 0xCECECECE:
		store.Format = "JCEKS"
	case data[0] == 0x30:
		store.Format = "PKCS#12"
		store.Unread = "the store's contents are under its password"
	case strings.HasSuffix(strings.ToLower(rel), ".bks"):
		store.Format = "BKS"
		store.Unread = "the store's contents are under its password"
	default:
		return nil
	}
	store.Name = store.Format + " keystore"
	out := []CBOMMaterial{store}
	if store.Unread != "" {
		return out
	}
	p := data[4:]
	u4 := func() (uint32, bool) {
		if len(p) < 4 {
			return 0, false
		}
		v := binary.BigEndian.Uint32(p)
		p = p[4:]
		return v, true
	}
	take := func(n int) ([]byte, bool) {
		if n < 0 || n > len(p) {
			return nil, false
		}
		v := p[:n]
		p = p[n:]
		return v, true
	}
	utf := func() (string, bool) {
		if len(p) < 2 {
			return "", false
		}
		n := int(binary.BigEndian.Uint16(p))
		p = p[2:]
		v, ok := take(n)
		return string(v), ok
	}
	version, ok1 := u4()
	count, ok2 := u4()
	if !ok1 || !ok2 || (version != 1 && version != 2) || count > 100000 {
		return out
	}
	cert := func(alias string) (CBOMMaterial, bool) {
		m := CBOMMaterial{File: rel, Entry: alias, Format: store.Format}
		if version == 2 {
			if _, ok := utf(); !ok {
				return m, false
			}
		}
		n, ok := u4()
		if !ok {
			return m, false
		}
		der, ok := take(int(n))
		if !ok {
			return m, false
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			m.Kind, m.Name = "certificate", "certificate "+alias
			m.Unread = "not an X.509 certificate this build parses"
			return m, true
		}
		cbomCertificate(&m, c)
		return m, true
	}
	for i := uint32(0); i < count; i++ {
		tag, ok := u4()
		if !ok {
			break
		}
		alias, ok := utf()
		if !ok {
			break
		}
		if _, ok := take(8); !ok { // the entry's date
			break
		}
		switch tag {
		case 1: // a private key and its certificate chain
			n, ok := u4()
			if !ok {
				return out
			}
			if _, ok := take(int(n)); !ok {
				return out
			}
			chain, ok := u4()
			if !ok || chain > 1000 {
				return out
			}
			key := CBOMMaterial{File: rel, Entry: alias, Kind: "private-key", Format: store.Format, Encrypted: true}
			var certs []CBOMMaterial
			for c := uint32(0); c < chain; c++ {
				m, ok := cert(alias)
				if !ok {
					return out
				}
				certs = append(certs, m)
			}
			if len(certs) > 0 {
				// The key is the first certificate's subject key.
				key.Algorithm, key.Size, key.key = certs[0].Algorithm, certs[0].Size, certs[0].key
			}
			key.Name = cbomKeyName(key)
			out = append(out, key)
			out = append(out, certs...)
		case 2: // a trusted certificate
			m, ok := cert(alias)
			if !ok {
				return out
			}
			out = append(out, m)
		default:
			// A JCEKS secret key is a serialized object whose length the
			// format does not state: the entries after it are not read.
			out[0].Unread = "entries after " + strconv.Quote(alias) + " (a sealed secret key, whose length the format does not state)"
			if tag == 3 {
				out = append(out, CBOMMaterial{File: rel, Entry: alias, Kind: "secret-key", Name: "secret key", Format: store.Format, Encrypted: true})
			}
			return out
		}
	}
	return out
}

// Settings.

var (
	reOpenSSLSetting = regexp.MustCompile(`^\s*(MinProtocol|MaxProtocol|CipherString|Ciphersuites|Groups|Curves|SignatureAlgorithms|default_md|default_bits)\s*=\s*(.+?)\s*$`)
	reNginxSetting   = regexp.MustCompile(`^\s*(ssl_protocols|ssl_ciphers|ssl_ecdh_curve|ssl_conf_command|proxy_ssl_protocols|proxy_ssl_ciphers)\s+(.+?)\s*;`)
	reApacheSetting  = regexp.MustCompile(`^\s*(SSLProtocol|SSLCipherSuite|SSLProxyProtocol|SSLProxyCipherSuite|SSLOpenSSLConfCmd)\s+(.+?)\s*$`)
	reSSHSetting     = regexp.MustCompile(`(?i)^\s*(Ciphers|MACs|KexAlgorithms|HostKeyAlgorithms|PubkeyAcceptedAlgorithms|PubkeyAcceptedKeyTypes|CASignatureAlgorithms)\s+(\S.*?)\s*$`)
)

// javaSecuritySettings: the java.security properties that choose or
// forbid algorithms.
var javaSecuritySettings = map[string]bool{"jdk.tls.disabledAlgorithms": true, "jdk.certpath.disabledAlgorithms": true,
	"jdk.jar.disabledAlgorithms": true, "jdk.tls.legacyAlgorithms": true, "jdk.security.legacyAlgorithms": true,
	"jdk.tls.keyLimits": true, "jdk.tls.server.defaultDHEParameters": true, "jdk.tls.namedGroups": true,
	"securerandom.source": true, "securerandom.strongAlgorithms": true, "securerandom.drbg.config": true,
	"keystore.type": true, "jdk.disabled.namedCurves": true, "jdk.xml.dsig.secureValidationPolicy": true,
	"crypto.policy": true}

// cbomSettings reads the cryptography settings a configuration file
// states: OpenSSL's, the JDK's java.security, nginx's and Apache's TLS
// directives, and OpenSSH's algorithm lists.
func cbomSettings(rel, base string, data []byte) []CBOMSetting {
	ext := path.Ext(base)
	var kind string
	switch {
	case base == "openssl.cnf" || base == "openssl.conf" || strings.HasPrefix(base, "openssl") && ext == ".cnf":
		kind = "openssl"
	case base == "java.security" || ext == ".security":
		kind = "java.security"
	case base == "sshd_config" || base == "ssh_config" || strings.Contains(rel, "sshd_config.d/") || strings.Contains(rel, "ssh_config.d/"):
		kind = "ssh"
	case ext == ".conf" || ext == ".vhost" || ext == ".nginx" || base == "nginx.conf.template" || strings.HasSuffix(base, ".conf.template") ||
		strings.HasSuffix(base, ".conf.j2") || base == ".htaccess":
		kind = "web"
	default:
		return nil
	}
	var out []CBOMSetting
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], "\r")
		line := i + 1
		if t := strings.TrimSpace(l); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		switch kind {
		case "openssl":
			if m := reOpenSSLSetting.FindStringSubmatch(l); m != nil {
				s := CBOMSetting{File: rel, Line: line, Kind: kind, Key: m[1], Value: m[2]}
				if m[1] == "MinProtocol" || m[1] == "MaxProtocol" {
					if a, ok := parseTLSName(m[2]); ok {
						s.assets = []CryptoAsset{a}
					}
				}
				if m[1] == "default_md" {
					if a, ok := parseHashName(m[2]); ok {
						s.assets = []CryptoAsset{a}
					}
				}
				if m[1] == "CipherString" || m[1] == "Ciphersuites" {
					cbomCipherSetting(&s, m[2])
				}
				out = append(out, s)
			}
		case "java.security":
			key, value, ok := strings.Cut(l, "=")
			key = strings.TrimSpace(key)
			if !ok || !javaSecuritySettings[key] {
				continue
			}
			value = strings.TrimSpace(value)
			for strings.HasSuffix(value, "\\") && i+1 < len(lines) {
				i++
				value = strings.TrimSpace(strings.TrimSuffix(value, "\\")) + " " + strings.TrimSpace(strings.TrimRight(lines[i], "\r"))
			}
			out = append(out, CBOMSetting{File: rel, Line: line, Kind: kind, Key: key, Value: value})
		case "ssh":
			if m := reSSHSetting.FindStringSubmatch(l); m != nil {
				out = append(out, CBOMSetting{File: rel, Line: line, Kind: kind, Key: m[1], Value: m[2],
					assets: append([]CryptoAsset{protocol("SSH", "ssh", "")}, sshNameList(m[2], true)...)})
			}
		case "web":
			if m := reNginxSetting.FindStringSubmatch(l); m != nil {
				s := CBOMSetting{File: rel, Line: line, Kind: "nginx", Key: m[1], Value: m[2]}
				switch {
				case strings.HasSuffix(m[1], "ssl_protocols"):
					s.assets = cbomTLSVersions(strings.Fields(m[2]))
				case strings.HasSuffix(m[1], "ssl_ciphers"), m[1] == "ssl_conf_command":
					cbomCipherSetting(&s, m[2])
				}
				out = append(out, s)
			} else if m := reApacheSetting.FindStringSubmatch(l); m != nil {
				s := CBOMSetting{File: rel, Line: line, Kind: "apache", Key: m[1], Value: m[2]}
				switch {
				case strings.HasSuffix(m[1], "Protocol"):
					s.assets = cbomTLSVersions(strings.Fields(m[2]))
				case strings.HasSuffix(m[1], "CipherSuite"), m[1] == "SSLOpenSSLConfCmd":
					cbomCipherSetting(&s, m[2])
				}
				out = append(out, s)
			}
		}
	}
	return out
}

// cbomTLSVersions reads the versions a protocol list enables: nginx's
// "TLSv1.2 TLSv1.3", Apache's "all -SSLv3 +TLSv1.2". A version taken
// away (-SSLv3) is not one in use.
func cbomTLSVersions(tokens []string) []CryptoAsset {
	var out []CryptoAsset
	seen := map[CryptoAsset]bool{}
	for _, t := range tokens {
		if strings.HasPrefix(t, "-") {
			continue
		}
		t = strings.TrimPrefix(t, "+")
		a, ok := parseTLSName(t)
		if strings.EqualFold(t, "all") {
			a, ok = tlsProtocol, true
		}
		if ok && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

// sshString is s in the SSH wire format: its length, then its bytes.
func sshString(s string) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(s)))
	return append(out, s...)
}
