package core

import (
	"fmt"
	"regexp"
	"strings"
)

// TLS cipher suites. A suite's name states its algorithms: the key
// exchange, the authentication, the cipher and the MAC or handshake hash
// (TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256 is ECDH, RSA, AES-128-GCM and
// SHA-256). The CBOM lists a suite as a protocol asset and each of its
// algorithms as an algorithm asset named at the same line.

type tlsSuiteEntry struct {
	Name    string // IANA's
	ID      uint16
	Rec     byte     // IANA's Recommended column: Y, N, or D (discouraged)
	OpenSSL []string // OpenSSL's names for it
}

// tlsSuite is a suite read from its IANA name.
type tlsSuite struct {
	tlsSuiteEntry
	TLS13       bool
	KeyExchange string // as the name writes it: ECDHE, DHE, RSA, PSK; empty in TLS 1.3
	Auth        string // RSA, ECDSA, DSS, anon, PSK; empty when the name gives none
	Export      bool
	Cipher      string // AES_128_GCM, 3DES_EDE_CBC, NULL
	Hash        string // MD5, SHA, SHA256; empty for a CCM suite (SHA-256)
}

var tlsSuiteHashes = map[string]bool{"MD5": true, "SHA": true, "SHA256": true, "SHA384": true, "SHA512": true, "SM3": true}

// tlsSuiteByName: every spelling of every suite: IANA's, the JDK's SSL_
// names, OpenSSL's, Go's and rustls's. A variable, not init: the catalog
// is built from it when the package's variables are.
var tlsSuiteByName = buildTLSSuites()

func buildTLSSuites() map[string]*tlsSuite {
	tlsSuiteByName := map[string]*tlsSuite{}
	for _, e := range tlsSuiteTable {
		s := parseTLSSuite(e)
		tlsSuiteByName[e.Name] = s
		rest := strings.TrimPrefix(e.Name, "TLS_")
		if !s.TLS13 {
			// The JDK's names for the suites SSL 3.0 defined.
			tlsSuiteByName["SSL_"+rest] = s
		} else {
			tlsSuiteByName["TLS13_"+rest] = s // rustls
		}
		for _, n := range e.OpenSSL {
			tlsSuiteByName[n] = s
		}
	}
	// Go's names for the ChaCha20 suites before they took the hash.
	for _, a := range []string{"ECDHE_RSA", "ECDHE_ECDSA"} {
		tlsSuiteByName["TLS_"+a+"_WITH_CHACHA20_POLY1305"] = tlsSuiteByName["TLS_"+a+"_WITH_CHACHA20_POLY1305_SHA256"]
	}
	return tlsSuiteByName
}

// lookupTLSSuite reads a suite name as IANA, the JDK, OpenSSL, Go or
// rustls write it.
func lookupTLSSuite(name string) (*tlsSuite, bool) {
	s, ok := tlsSuiteByName[name]
	return s, ok
}

// parseTLSSuite reads a suite's parts from its IANA name.
func parseTLSSuite(e tlsSuiteEntry) *tlsSuite {
	s := &tlsSuite{tlsSuiteEntry: e}
	rest := strings.TrimPrefix(e.Name, "TLS_")
	kx, ciph, ok := strings.Cut(rest, "_WITH_")
	if !ok {
		// TLS 1.3: TLS_AES_128_GCM_SHA256 is the AEAD and the HKDF hash.
		s.TLS13 = true
		ciph = rest
	} else {
		var toks []string
		for _, t := range strings.Split(kx, "_") {
			if strings.HasPrefix(t, "EXPORT") {
				s.Export = true
				continue
			}
			toks = append(toks, t)
		}
		if len(toks) > 1 && toks[0] == "SRP" && toks[1] == "SHA" {
			toks = toks[1:]
			toks[0] = "SRP"
		}
		if len(toks) > 0 {
			s.KeyExchange = toks[0]
		}
		if len(toks) > 1 {
			s.Auth = toks[1]
		}
	}
	if i := strings.LastIndex(ciph, "_"); i > 0 && tlsSuiteHashes[ciph[i+1:]] {
		s.Cipher, s.Hash = ciph[:i], ciph[i+1:]
	} else {
		s.Cipher = ciph
	}
	if s.Cipher == "NULL_NULL" {
		s.Cipher = "NULL" // TLS_NULL_WITH_NULL_NULL: no protection at all
	}
	if s.TLS13 && tlsSuiteHashes[s.Cipher] {
		s.Cipher = "NULL" // TLS_SHA256_SHA256: integrity only (RFC 9150)
	}
	return s
}

// asset is the suite as a protocol asset.
func (s *tlsSuite) asset() CryptoAsset {
	a := CryptoAsset{Type: "protocol", Name: s.Name, Protocol: "tls", CipherSuite: s.Name}
	if s.TLS13 {
		a.Version = "1.3"
	}
	return a
}

// cipherAsset is the suite's bulk cipher, if it is one the catalog names.
func (s *tlsSuite) cipherAsset() (CryptoAsset, bool) {
	c := strings.ToLower(strings.ReplaceAll(s.Cipher, "_", "-"))
	switch {
	case c == "null" || c == "":
		return CryptoAsset{}, false
	case c == "idea-cbc":
		return CryptoAsset{Type: "algorithm", Name: "IDEA-CBC", Primitive: "block-cipher", Mode: "cbc"}, true
	case strings.HasPrefix(c, "3des-ede"):
		c = "des-ede3" + strings.TrimPrefix(c, "3des-ede")
	case strings.HasPrefix(c, "des40") || strings.HasPrefix(c, "des-cbc-40"):
		c = "des-cbc"
	case strings.HasPrefix(c, "rc4"):
		c = "rc4"
	case c == "rc2-cbc-40":
		c = "rc2-40-cbc"
	}
	c = strings.TrimSuffix(c, "-8") // AES_128_CCM_8: an 8-byte tag
	return parseNodeCipher(c)
}

// parts is the suite's algorithms: key exchange, authentication, cipher,
// then the MAC (a suite with a CBC or stream cipher) or the handshake
// hash (an AEAD suite).
func (s *tlsSuite) parts() []CryptoAsset {
	var out []CryptoAsset
	switch s.KeyExchange {
	case "ECDHE", "ECDH":
		out = append(out, algorithm("ECDH", "key-agree"))
	case "DHE", "DH":
		out = append(out, algorithm("FFDH", "key-agree"))
	case "RSA":
		out = append(out, algorithm("RSA", "pke"))
	}
	switch s.Auth {
	case "RSA":
		if s.KeyExchange != "RSA" {
			out = append(out, algorithm("RSA", "signature"))
		}
	case "ECDSA":
		out = append(out, algorithm("ECDSA", "signature"))
	case "DSS":
		out = append(out, algorithm("DSA", "signature"))
	}
	c, ok := s.cipherAsset()
	if ok {
		out = append(out, c)
	}
	h := s.Hash
	if h == "" && strings.Contains(s.Cipher, "CCM") {
		h = "SHA256"
	}
	if n, ok := hashName(h); ok && h != "" {
		if s.TLS13 || c.Primitive == "ae" {
			out = append(out, algorithm(n, "hash"))
		} else {
			out = append(out, algorithm("HMAC-"+n, "mac"))
		}
	}
	return out
}

// weakness says why a suite is weak: it does not encrypt, uses export
// keys, authenticates no one, uses a broken cipher or MAC, or IANA marks it
// discouraged. A suite whose MAC is HMAC-SHA-1 is not weak for that: its
// HMAC-SHA-1 asset says so.
func (s *tlsSuite) weakness() string {
	c := strings.ToUpper(s.Cipher)
	switch {
	case c == "NULL":
		return "the suite does not encrypt (NULL cipher)"
	case s.Export:
		return "an export suite: 40- or 56-bit keys"
	case s.Auth == "anon" || s.KeyExchange == "NULL":
		return "anonymous key exchange: the peer is not authenticated"
	case strings.HasPrefix(c, "RC4"):
		return "RC4 is broken"
	case strings.HasPrefix(c, "3DES"):
		return "Triple DES has a 64-bit block; NIST disallows it for encryption after 2023"
	case strings.HasPrefix(c, "DES"):
		return "DES has a 56-bit key"
	case strings.HasPrefix(c, "RC2"):
		return "RC2 is broken"
	case s.Hash == "MD5":
		return "MD5 is broken: collisions are practical"
	case s.Rec == 'D':
		switch s.KeyExchange {
		case "RSA", "DH", "ECDH":
			return "IANA marks this suite discouraged: its key exchange has no forward secrecy"
		}
		return "IANA marks this suite discouraged"
	}
	return ""
}

// tlsSuiteAssets is a suite asset and its algorithms; any other asset
// alone.
func tlsSuiteAssets(a CryptoAsset) []CryptoAsset {
	s, ok := lookupTLSSuite(a.CipherSuite)
	if !ok {
		return []CryptoAsset{a}
	}
	return append([]CryptoAsset{a}, s.parts()...)
}

// tlsSuiteIdentifier is a suite's code point as CycloneDX writes it:
// "0xC0,0x2F".
func tlsSuiteIdentifier(s *tlsSuite) string {
	return fmt.Sprintf("0x%02X,0x%02X", s.ID>>8, s.ID&0xff)
}

// OpenSSL cipher strings: "ECDHE+AESGCM:!aNULL:DES-CBC3-SHA". A suite name
// in one is a suite; a keyword names a set of suites that depends on the
// OpenSSL version, so it is read for the algorithms it names (AESGCM is
// AES-GCM) and is otherwise listed as not expanded.

// opensslKeywordAssets: keywords that select by one algorithm.
var opensslKeywordAssets = func() map[string]CryptoAsset {
	m := map[string]CryptoAsset{}
	cipher := func(k, node string) {
		if a, ok := parseNodeCipher(node); ok {
			m[k] = a
		}
	}
	cipher("AESGCM", "aes-gcm")
	cipher("AESCCM", "aes-ccm")
	cipher("AESCCM8", "aes-ccm")
	cipher("AES", "aes")
	cipher("AES128", "aes-128")
	cipher("AES256", "aes-256")
	cipher("CAMELLIA", "camellia")
	cipher("CAMELLIA128", "camellia-128")
	cipher("CAMELLIA256", "camellia-256")
	cipher("ARIA", "aria")
	cipher("ARIA128", "aria-128")
	cipher("ARIA256", "aria-256")
	cipher("ARIAGCM", "aria-gcm")
	cipher("SEED", "seed")
	cipher("3DES", "des-ede3")
	cipher("DES", "des")
	cipher("RC2", "rc2")
	m["CHACHA20"] = algorithm("ChaCha20-Poly1305", "ae")
	m["RC4"] = algorithm("RC4", "stream-cipher")
	m["IDEA"] = algorithm("IDEA", "block-cipher")
	m["MD5"] = algorithm("HMAC-MD5", "mac")
	m["SHA1"] = algorithm("HMAC-SHA-1", "mac")
	m["SHA"] = algorithm("HMAC-SHA-1", "mac")
	for _, k := range []string{"kECDHE", "ECDHE", "EECDH", "kEECDH", "ECDH", "kECDH"} {
		m[k] = algorithm("ECDH", "key-agree")
	}
	for _, k := range []string{"kDHE", "kEDH", "DHE", "EDH", "DH", "kDH", "kDHr", "kDHd"} {
		m[k] = algorithm("FFDH", "key-agree")
	}
	m["kRSA"] = algorithm("RSA", "pke")
	m["RSA"] = algorithm("RSA", "pke")
	m["aRSA"] = algorithm("RSA", "signature")
	m["aECDSA"] = algorithm("ECDSA", "signature")
	m["ECDSA"] = algorithm("ECDSA", "signature")
	m["aDSS"] = algorithm("DSA", "signature")
	m["DSS"] = algorithm("DSA", "signature")
	return m
}()

// opensslKeywords: the other keywords a cipher string may hold.
var opensslKeywords = func() map[string]bool {
	m := map[string]bool{}
	for _, k := range strings.Fields(`DEFAULT COMPLEMENTOFDEFAULT ALL COMPLEMENTOFALL HIGH MEDIUM LOW EXP EXPORT EXPORT40 EXPORT56
eNULL NULL aNULL ADH AECDH aDH aECDH PSK kPSK aPSK kECDHEPSK kDHEPSK kRSAPSK ECDHEPSK DHEPSK RSAPSK kSRP aSRP SRP
SUITEB128 SUITEB128ONLY SUITEB128C2 SUITEB192 SHA256 SHA384 TLSv1.3 TLSv1.2 TLSv1.0 TLSv1 SSLv3 SSLv2 CBC FIPS
aGOST aGOST01 aGOST12 kGOST kGOST18 GOST94 GOST89MAC GOST2012 kECDHEPSK CECPQ1 kCECPQ1`) {
		m[k] = true
	}
	return m
}()

var opensslVersionKeywords = map[string]bool{"TLSv1.3": true, "TLSv1.2": true, "TLSv1.0": true, "TLSv1": true, "SSLv3": true, "SSLv2": true}

var reOpenSSLSecLevel = regexp.MustCompile(`^(STRENGTH|SECLEVEL=\d)$`)

// cipherList is what a cipher string names.
type cipherList struct {
	Assets []CryptoAsset
	// Rules: enabled keywords whose suites were not listed.
	Rules []string
	// Suites: the number of suites named outright.
	Suites int
}

// parseCipherList reads an OpenSSL cipher string, a TLS 1.3 suite list,
// or a list of suite names separated by commas or spaces. ok is false
// when a token is neither a suite nor a keyword: the string is not one.
func parseCipherList(v string) (cipherList, bool) {
	var out cipherList
	// "DEFAULT@SECLEVEL=2": a level glued to a keyword.
	toks := strings.FieldsFunc(v, func(r rune) bool { return r == ':' || r == ',' || r == ' ' || r == '\t' || r == '@' })
	if len(toks) == 0 {
		return out, false
	}
	known := func(t string) bool {
		if _, ok := lookupTLSSuite(t); ok {
			return true
		}
		for _, p := range strings.Split(t, "+") {
			if _, ok := opensslKeywordAssets[p]; !ok && !opensslKeywords[p] {
				return false
			}
		}
		return true
	}
	seen := map[CryptoAsset]bool{}
	add := func(a CryptoAsset) {
		if !seen[a] {
			seen[a] = true
			out.Assets = append(out.Assets, a)
		}
	}
	for _, t := range toks {
		if reOpenSSLSecLevel.MatchString(t) {
			continue
		}
		switch t[0] {
		case '!', '-', '+':
			// Taken away, or moved to the end of the list: nothing added.
			if !known(t[1:]) {
				return cipherList{}, false
			}
			continue
		}
		if !known(t) {
			return cipherList{}, false
		}
		if s, ok := lookupTLSSuite(t); ok {
			add(s.asset())
			out.Suites++
			continue
		}
		whole := true
		for _, p := range strings.Split(t, "+") {
			if a, ok := opensslKeywordAssets[p]; ok {
				add(a)
			} else if !opensslVersionKeywords[p] {
				// A version alone ("TLSv1.2", a minVersion beside a cipher
				// list) narrows a selection and selects no algorithm.
				whole = false
			}
		}
		if !whole {
			out.Rules = append(out.Rules, t)
		}
	}
	return out, true
}

// goTLSSuiteConstants: crypto/tls's cipher-suite constants.
var goTLSSuiteConstants = []string{"TLS_AES_128_GCM_SHA256", "TLS_AES_256_GCM_SHA384", "TLS_CHACHA20_POLY1305_SHA256", "TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA", "TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256", "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256", "TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA", "TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384", "TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305", "TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256", "TLS_ECDHE_ECDSA_WITH_RC4_128_SHA", "TLS_ECDHE_RSA_WITH_3DES_EDE_CBC_SHA", "TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA", "TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256", "TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256", "TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA", "TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384", "TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305", "TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256", "TLS_ECDHE_RSA_WITH_RC4_128_SHA", "TLS_RSA_WITH_3DES_EDE_CBC_SHA", "TLS_RSA_WITH_AES_128_CBC_SHA", "TLS_RSA_WITH_AES_128_CBC_SHA256", "TLS_RSA_WITH_AES_128_GCM_SHA256", "TLS_RSA_WITH_AES_256_CBC_SHA", "TLS_RSA_WITH_AES_256_GCM_SHA384", "TLS_RSA_WITH_RC4_128_SHA"}

// TLSSuiteAlgorithms names a cipher-suite asset's algorithms
// ("ECDH, RSA, AES-128-GCM, SHA-256"); empty for any other asset.
func TLSSuiteAlgorithms(a CryptoAsset) string {
	s, ok := lookupTLSSuite(a.CipherSuite)
	if !ok {
		return ""
	}
	var names []string
	for _, p := range s.parts() {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}
