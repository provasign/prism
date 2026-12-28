package core

import (
	"regexp"
	"strconv"
	"strings"
)

// curveBits is the size in the name of an elliptic curve: secp192r1, P-192,
// prime192v1, sect163k1, brainpoolP160r1, B-163.
var curveBits = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:secp|sect|prime|brainpoolp|nistp|nistk|nistb|c2pnb|c2tnb|p-|b-|k-)(\d{3})(?:$|[^0-9])`)

// CryptoWeakness says why a CBOM asset is weak: a broken or deprecated
// algorithm, a short key, a small curve, ECB mode or an old protocol
// version. It is empty when none of those apply. It reads the catalog's
// names ("HMAC-SHA-1", "RSA-1024", "EC-P-192", "TLS 1.0").
func CryptoWeakness(a CryptoAsset) string {
	if s, ok := lookupTLSSuite(a.CipherSuite); ok {
		return s.weakness()
	}
	name := a.Name
	toks := strings.FieldsFunc(strings.ToUpper(name), func(r rune) bool { return r == '-' || r == ' ' || r == '/' || r == '_' })
	has := func(t string) bool {
		for _, x := range toks {
			if x == t {
				return true
			}
		}
		return false
	}
	switch {
	case has("MD2"):
		return "MD2 is broken"
	case has("MD4"):
		return "MD4 is broken"
	case has("MD5"):
		return "MD5 is broken: collisions are practical"
	case has("SHA1") || hasSeq(toks, "SHA", "1"):
		if has("HMAC") || a.Primitive == "mac" {
			return "legacy SHA-1 MAC, review protocol requirements before migration"
		}
		return "SHA-1 is deprecated: collisions are practical"
	case has("RC4") || has("ARCFOUR"):
		return "RC4 is broken"
	case has("RC2"):
		return "RC2 is broken"
	case has("3DES") || has("DESEDE") || has("TRIPLEDES") || hasSeq(toks, "TRIPLE", "DES"):
		return "Triple DES has a 64-bit block; NIST disallows it for encryption after 2023"
	case has("DES"):
		return "DES has a 56-bit key"
	case has("BLOWFISH"):
		return "Blowfish has a 64-bit block"
	case strings.EqualFold(a.Mode, "ecb") || has("ECB"):
		return "ECB mode shows patterns in the plaintext"
	case has("SSL") || has("SSLV2") || has("SSLV3"):
		return "SSL is broken; use TLS 1.2 or later"
	}
	if a.Type == "protocol" || has("TLS") {
		v := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(a.Version)), "V")
		if v == "" {
			if i := strings.Index(strings.ToUpper(name), "TLS"); i >= 0 {
				v = strings.TrimSpace(name[i+3:])
			}
		}
		if v == "1.0" || v == "1" || v == "1.1" {
			return "TLS " + v + " is deprecated (RFC 8996); use TLS 1.2 or later"
		}
	}
	for i, t := range toks {
		if t != "RSA" && t != "DSA" && t != "DH" && t != "FFDH" {
			continue
		}
		size := 0
		if p, err := strconv.Atoi(a.Params); err == nil && i == 0 {
			size = p
		}
		// The size follows the name: RSA-1024, RSA-PSS-2048, DSA-1024.
		j := i + 1
		if j < len(toks) && toks[j] == "PSS" {
			j++
		}
		if j < len(toks) {
			if v, err := strconv.Atoi(toks[j]); err == nil && v >= 256 {
				size = v
			}
		}
		if j < len(toks) && (t == "DH" || t == "FFDH") {
			// The groups of RFC 2409 and 3526 by Node's names.
			if v := map[string]int{"MODP1": 768, "MODP2": 1024, "MODP5": 1536}[toks[j]]; v > 0 {
				size = v
			}
		}
		if t == "FFDH" {
			t = "Diffie-Hellman"
		}
		if size > 0 && size < 2048 {
			return t + " keys shorter than 2048 bits are too weak"
		}
	}
	for _, s := range []string{name, a.Curve} {
		if m := curveBits.FindStringSubmatch(s); m != nil {
			if bits, _ := strconv.Atoi(m[1]); bits < 224 {
				return "curves under 224 bits are too weak"
			}
		}
	}
	return ""
}

func hasSeq(toks []string, a, b string) bool {
	for i := 0; i+1 < len(toks); i++ {
		if toks[i] == a && toks[i+1] == b {
			return true
		}
	}
	return false
}
