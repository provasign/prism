package core

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// CryptoQuantum says what is known about an asset and quantum computers:
// a fact about the algorithm, with the standard that states it, never a
// verdict on the system. Whether a quantum-vulnerable use matters depends
// on what it protects and for how long, which the code does not show; a
// post-quantum algorithm is named as such, not called safe.
type CryptoQuantum struct {
	// Class: quantum-vulnerable (its security rests on factoring or
	// discrete logarithms, which Shor's algorithm solves), post-quantum
	// (designed to resist a quantum computer) or hybrid (a post-quantum
	// key exchange combined with a classical one).
	Class string `json:"class"`
	// Role: key establishment, encryption, signature or key (a key pair
	// whose use the site does not show). Key establishment and encryption
	// are exposed to data recorded now and decrypted later; a signature
	// only once forging is possible.
	Role string `json:"role,omitempty"`
	// Standard: the document that classes the algorithm (NIST IR 8547 for
	// the quantum-vulnerable families, the FIPS for a post-quantum
	// algorithm); empty when no NIST document names it.
	Standard string `json:"standard,omitempty"`
	// Level: the NIST post-quantum security category, as CycloneDX's
	// nistQuantumSecurityLevel: 0 for a quantum-vulnerable algorithm, the
	// FIPS category for a post-quantum parameter set; nil where NIST
	// defines none or the parameter set is not known.
	Level *int `json:"nistLevel,omitempty"`
}

const (
	QuantumVulnerable = "quantum-vulnerable"
	QuantumPost       = "post-quantum"
	QuantumHybrid     = "hybrid"
	nistIR8547        = "NIST IR 8547"
)

func quantumLevel(n int) *int { return &n }

// quantumRole is the role an asset's primitive names.
func quantumRole(primitive string) string {
	switch primitive {
	case "key-agree", "kem":
		return "key establishment"
	case "pke":
		return "encryption"
	case "signature":
		return "signature"
	}
	return "key"
}

// CryptoQuantumOf classes an algorithm asset. ok is false for an asset
// quantum computers do not class: a symmetric cipher, a hash, a MAC, a
// KDF, an algorithm the site does not name, a certificate or protocol
// (a TLS suite's key exchange and signature are assets of their own).
func CryptoQuantumOf(a CryptoAsset) (CryptoQuantum, bool) {
	if a.Type != "algorithm" || a.Name == "" {
		return CryptoQuantum{}, false
	}
	return cryptoQuantumName(a.Name, a.Primitive)
}

// cryptoQuantumName classes an algorithm by its catalog name ("RSA-2048",
// "ECDSA-SHA-256", "ML-KEM-768", "X25519MLKEM768").
func cryptoQuantumName(name, primitive string) (CryptoQuantum, bool) {
	up := strings.ToUpper(name)
	toks := strings.FieldsFunc(up, func(r rune) bool { return r == '-' || r == ' ' || r == '/' || r == '_' || r == '.' })
	if len(toks) == 0 {
		return CryptoQuantum{}, false
	}
	flat := strings.Join(toks, "")
	// A hybrid key exchange: ML-KEM with X25519, X448 or an ECDH curve
	// (X25519MLKEM768, SecP256r1MLKEM768).
	if strings.Contains(flat, "MLKEM") {
		for _, c := range []string{"X25519", "X448", "SECP", "P256", "P384", "P521", "CURVE25519"} {
			if strings.Contains(flat, c) {
				return CryptoQuantum{Class: QuantumHybrid, Role: "key establishment",
					Standard: "ML-KEM (FIPS 203) with a classical key exchange"}, true
			}
		}
	}
	at := func(i int) string {
		if i < len(toks) {
			return toks[i]
		}
		return ""
	}
	switch {
	case toks[0] == "ML" && at(1) == "KEM", toks[0] == "MLKEM":
		q := CryptoQuantum{Class: QuantumPost, Role: "key establishment", Standard: "FIPS 203"}
		q.Level = map[string]*int{"512": quantumLevel(1), "768": quantumLevel(3), "1024": quantumLevel(5)}[lastNumber(toks)]
		return q, true
	case toks[0] == "ML" && at(1) == "DSA", toks[0] == "MLDSA":
		q := CryptoQuantum{Class: QuantumPost, Role: "signature", Standard: "FIPS 204"}
		q.Level = map[string]*int{"44": quantumLevel(2), "65": quantumLevel(3), "87": quantumLevel(5)}[lastNumber(toks)]
		return q, true
	case toks[0] == "SLH" && at(1) == "DSA", toks[0] == "SLHDSA":
		q := CryptoQuantum{Class: QuantumPost, Role: "signature", Standard: "FIPS 205"}
		for _, t := range toks {
			// SLH-DSA-SHA2-128s: the strength before s or f names the
			// category.
			if n := len(t); n == 4 && (t[3] == 'S' || t[3] == 'F') {
				q.Level = map[string]*int{"128": quantumLevel(1), "192": quantumLevel(3), "256": quantumLevel(5)}[t[:3]]
			}
		}
		return q, true
	case toks[0] == "LMS", toks[0] == "HSS", toks[0] == "XMSS", toks[0] == "XMSSMT":
		return CryptoQuantum{Class: QuantumPost, Role: "signature", Standard: "NIST SP 800-208"}, true
	case toks[0] == "FALCON", toks[0] == "FN" && at(1) == "DSA", toks[0] == "SPHINCS+", toks[0] == "SPHINCS":
		return CryptoQuantum{Class: QuantumPost, Role: "signature"}, true
	case toks[0] == "FRODOKEM", toks[0] == "HQC", toks[0] == "BIKE", toks[0] == "NTRU", toks[0] == "NTRUPRIME",
		toks[0] == "CLASSIC" && at(1) == "MCELIECE", toks[0] == "KYBER":
		return CryptoQuantum{Class: QuantumPost, Role: "key establishment"}, true
	case toks[0] == "DILITHIUM":
		return CryptoQuantum{Class: QuantumPost, Role: "signature"}, true
	}
	role := quantumRole(primitive)
	vuln := func(std string) (CryptoQuantum, bool) {
		return CryptoQuantum{Class: QuantumVulnerable, Role: role, Standard: std, Level: quantumLevel(0)}, true
	}
	switch toks[0] {
	case "RSA", "DSA", "ECDSA", "ECDH", "EC", "ECIES", "FFDH", "DH", "DHE", "ECDHE", "XDH", "X25519", "X448",
		"ED25519", "ED448", "ED25519PH", "ED448PH", "EDDSA", "DHKEM":
		// "RSA" or "RSA-2048" is a key the catalog types as encryption
		// (KeyPairGenerator "RSA"); it signs as often. Only a named scheme
		// (RSA-OAEP, RSA-PSS) says which.
		if toks[0] == "RSA" && primitive == "pke" && (len(toks) == 1 || len(toks) == 2 && lastNumber(toks[1:]) == toks[1]) {
			role = "key"
		}
		if role == "key" {
			switch toks[0] {
			case "ECDH", "ECDHE", "FFDH", "DH", "DHE", "XDH", "X25519", "X448", "DHKEM", "ECIES":
				role = "key establishment"
			case "DSA", "ECDSA", "ED25519", "ED448", "ED25519PH", "ED448PH", "EDDSA":
				role = "signature"
			}
		}
		return vuln(nistIR8547)
	case "ELGAMAL", "SM2", "BN256":
		return vuln("")
	case "GOST":
		if at(1) == "R" && at(2) == "34" && at(3) == "10" {
			return vuln("")
		}
	case "ISO":
		// ISO 9796-2 signatures are RSA signatures.
		if at(1) == "9796" {
			return vuln(nistIR8547)
		}
	case "NACL":
		if strings.Contains(flat, "X25519") {
			role = "encryption"
			return vuln(nistIR8547)
		}
	}
	return CryptoQuantum{}, false
}

// lastNumber is the last all-digit token ("768" in ML-KEM-768).
func lastNumber(toks []string) string {
	for i := len(toks) - 1; i >= 0; i-- {
		if t := toks[i]; t != "" && strings.Trim(t, "0123456789") == "" {
			return t
		}
	}
	return ""
}

// CryptoQuantumOfKey classes a key or certificate file by its key's
// algorithm ("RSA-2048", "EC-P-256", "Ed25519").
func CryptoQuantumOfKey(algorithm string) (CryptoQuantum, bool) {
	if algorithm == "" {
		return CryptoQuantum{}, false
	}
	return cryptoQuantumName(algorithm, "")
}

// cryptoQuantumNotRead is what a quantum reading of the CBOM does not
// cover, said wherever its labels are shown.
const cryptoQuantumNotRead = "cryptography inside dependencies, and key exchanges a TLS library or runtime chooses by default"

// Label writes the class with its standard and role, as a CBOM property
// and the explorer show it: "quantum-vulnerable (NIST IR 8547), signature".
func (q CryptoQuantum) Label() string {
	s := q.Class
	if q.Standard != "" {
		s += " (" + q.Standard + ")"
	}
	if q.Role != "" {
		s += ", " + q.Role
	}
	return s
}

// cbomQuantum sorts the unclassified keys and labels the report's assets
// and key files.
func cbomQuantum(rep *CBOMReport) {
	sort.Strings(rep.Unclassified)
	rep.QuantumNotRead = cryptoQuantumNotRead
	for i := range rep.Assets {
		if q, ok := CryptoQuantumOf(rep.Assets[i].Asset); ok {
			rep.Assets[i].Quantum = &q
		}
	}
	for i := range rep.Materials {
		if q, ok := CryptoQuantumOfKey(rep.Materials[i].Algorithm); ok {
			rep.Materials[i].Quantum = &q
		}
	}
}

// writeCBOMQuantumText writes the quantum view of a CBOM: the sites of
// quantum-vulnerable algorithms by role, and the post-quantum and hybrid
// ones. Counts and sites, never a verdict: whether a use matters depends
// on what it protects, which the code does not show.
func writeCBOMQuantumText(b *strings.Builder, rep CBOMReport) {
	type use struct {
		name  string
		sites int
	}
	roles := []string{"key establishment", "encryption", "signature", "key"}
	byRole := map[string][]use{}
	var post, hybrid []string
	vuln, vulnTests, noCaller, exported := 0, 0, 0, 0
	for _, a := range rep.Assets {
		q, ok := CryptoQuantumOf(a.Asset)
		if !ok {
			continue
		}
		switch q.Class {
		case QuantumVulnerable:
			byRole[q.Role] = append(byRole[q.Role], use{a.Asset.Name, len(a.Sites)})
			vuln += len(a.Sites)
			for _, s := range a.Sites {
				switch {
				case s.Test:
					vulnTests++
				case s.Uncalled == cbomNoCaller:
					noCaller++
				case s.Uncalled == cbomExportedCaller:
					exported++
				}
			}
		case QuantumPost, QuantumHybrid:
			s := a.Asset.Name
			if q.Standard != "" {
				s += " (" + q.Standard + ")"
			}
			s += " " + strconv.Itoa(len(a.Sites))
			if q.Class == QuantumHybrid {
				hybrid = append(hybrid, s)
			} else {
				post = append(post, s)
			}
		}
	}
	keyFiles, keyTests := 0, 0
	for _, m := range rep.Materials {
		if q, ok := CryptoQuantumOfKey(m.Algorithm); ok && q.Class == QuantumVulnerable {
			keyFiles++
			if m.Test {
				keyTests++
			}
		}
	}
	if vuln == 0 && keyFiles == 0 {
		b.WriteString("quantum-vulnerable algorithms: none found in the code and files read\n")
	} else {
		fmt.Fprintf(b, "quantum-vulnerable, as NIST IR 8547 classes RSA, DSA, DH, ECDH, ECDSA and EdDSA: %d site(s)", vuln)
		if vulnTests > 0 {
			fmt.Fprintf(b, ", %d in tests", vulnTests)
		}
		b.WriteString("\n")
		for _, r := range roles {
			us := byRole[r]
			if len(us) == 0 {
				continue
			}
			sort.SliceStable(us, func(i, j int) bool { return us[i].sites > us[j].sites })
			parts := make([]string, len(us))
			for i, u := range us {
				parts[i] = u.name + " " + strconv.Itoa(u.sites)
			}
			fmt.Fprintf(b, "  %-18s %s\n", r, strings.Join(parts, ", "))
		}
		if rep.CallersChecked && noCaller+exported > 0 {
			fmt.Fprintf(b, "  outside tests, %d in functions with no caller found in the repository, %d in exported ones nothing in it calls\n", noCaller, exported)
			fmt.Fprintf(b, "  (the call graph does not see every caller: %s)\n", rep.CallerCaveat)
		}
		if keyFiles > 0 {
			fmt.Fprintf(b, "  %-18s %d", "key/cert files", keyFiles)
			if keyTests > 0 {
				fmt.Fprintf(b, ", %d test data", keyTests)
			}
			b.WriteString("\n")
		}
	}
	if len(post) == 0 {
		b.WriteString("post-quantum algorithms: none found\n")
	} else {
		fmt.Fprintf(b, "post-quantum: %s\n", strings.Join(post, ", "))
	}
	if len(hybrid) > 0 {
		fmt.Fprintf(b, "hybrid key exchange: %s\n", strings.Join(hybrid, ", "))
	}
	fmt.Fprintf(b, "not read for these: %s\n", cryptoQuantumNotRead)
}
