package core

import (
	"crypto/elliptic"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"time"
)

// An EC key or certificate can carry its curve as explicit parameters (the
// prime, the coefficients, the base point and the order) instead of the
// curve's name. crypto/x509 refuses those. These read the parameters and
// name the curve when they are one of the named NIST curves.

var (
	oidECPublicKey = asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}
	oidPrimeField  = asn1.ObjectIdentifier{1, 2, 840, 10045, 1, 1}
	// The ECDSA signature algorithms of a certificate read here.
	ecdsaSigOIDs = map[string]x509.SignatureAlgorithm{
		"1.2.840.10045.4.1":   x509.ECDSAWithSHA1,
		"1.2.840.10045.4.3.2": x509.ECDSAWithSHA256,
		"1.2.840.10045.4.3.3": x509.ECDSAWithSHA384,
		"1.2.840.10045.4.3.4": x509.ECDSAWithSHA512,
	}
)

// cbomExplicitCurve names the curve that explicit EC parameters (SEC 1
// SpecifiedECDomain) describe: by its prime, coefficient b and order.
func cbomExplicitCurve(der []byte) (CryptoAsset, int, bool) {
	var p struct {
		Version int
		Field   struct {
			Type  asn1.ObjectIdentifier
			Prime *big.Int
		}
		Curve struct {
			A, B []byte
			Seed asn1.BitString `asn1:"optional"`
		}
		Base     []byte
		Order    *big.Int
		Cofactor *big.Int `asn1:"optional"`
	}
	if _, err := asn1.Unmarshal(der, &p); err != nil || !p.Field.Type.Equal(oidPrimeField) || p.Field.Prime == nil || p.Order == nil {
		return CryptoAsset{}, 0, false
	}
	b := new(big.Int).SetBytes(p.Curve.B)
	for _, c := range []elliptic.Curve{elliptic.P224(), elliptic.P256(), elliptic.P384(), elliptic.P521()} {
		cp := c.Params()
		if cp.P.Cmp(p.Field.Prime) == 0 && cp.N.Cmp(p.Order) == 0 && cp.B.Cmp(b) == 0 {
			if a, ok := parseCurve(cp.Name); ok {
				return a, cp.BitSize, true
			}
		}
	}
	return algorithm("EC", "other"), p.Field.Prime.BitLen(), true
}

// cbomExplicitECKey reads an EC SubjectPublicKeyInfo (public) or an SEC 1
// ECPrivateKey whose curve is given by explicit parameters.
func cbomExplicitECKey(m *CBOMMaterial, der []byte, sec1 bool) bool {
	var params []byte
	if sec1 {
		var k struct {
			Version    int
			PrivateKey []byte
			Params     asn1.RawValue `asn1:"optional,tag:0"`
			PublicKey  asn1.RawValue `asn1:"optional,tag:1"`
		}
		if _, err := asn1.Unmarshal(der, &k); err != nil {
			return false
		}
		params = k.Params.Bytes // the [0] wrapper's content
	} else {
		var k struct {
			Algo struct {
				Algorithm  asn1.ObjectIdentifier
				Parameters asn1.RawValue `asn1:"optional"`
			}
			Key asn1.BitString
		}
		if _, err := asn1.Unmarshal(der, &k); err != nil || !k.Algo.Algorithm.Equal(oidECPublicKey) {
			return false
		}
		params = k.Algo.Parameters.FullBytes
	}
	a, n, ok := cbomExplicitCurve(params)
	if !ok {
		return false
	}
	m.key, m.Size, m.Algorithm = a, n, a.Name
	return true
}

// cbomExplicitECCertificate reads a certificate whose EC public key has
// explicit parameters: crypto/x509 does not parse the whole certificate.
func cbomExplicitECCertificate(m *CBOMMaterial, der []byte) bool {
	var c struct {
		TBS struct {
			Version   int `asn1:"optional,explicit,default:0,tag:0"`
			Serial    *big.Int
			SigAlg    pkix.AlgorithmIdentifier
			Issuer    asn1.RawValue
			Validity  struct{ NotBefore, NotAfter time.Time }
			Subject   asn1.RawValue
			PublicKey asn1.RawValue
		}
		SigAlg pkix.AlgorithmIdentifier
		Sig    asn1.BitString
	}
	if _, err := asn1.Unmarshal(der, &c); err != nil {
		return false
	}
	if !cbomExplicitECKey(m, c.TBS.PublicKey.FullBytes, false) {
		return false
	}
	key, size, alg := m.key, m.Size, m.Algorithm
	var subject, issuer pkix.RDNSequence
	_, _ = asn1.Unmarshal(c.TBS.Subject.FullBytes, &subject)
	_, _ = asn1.Unmarshal(c.TBS.Issuer.FullBytes, &issuer)
	var sn, in pkix.Name
	sn.FillFromRDNSequence(&subject)
	in.FillFromRDNSequence(&issuer)
	m.Kind = "certificate"
	m.Subject, m.Issuer = sn.String(), in.String()
	m.Name = cbomCertName(sn.CommonName, m.Subject)
	if c.TBS.Serial != nil {
		m.Serial = c.TBS.Serial.Text(16)
	}
	m.NotBefore, m.NotAfter = c.TBS.Validity.NotBefore.UTC().Format(time.RFC3339), c.TBS.Validity.NotAfter.UTC().Format(time.RFC3339)
	m.key, m.Size, m.Algorithm = key, size, alg
	if s, ok := ecdsaSigOIDs[c.SigAlg.Algorithm.String()]; ok {
		m.SignatureAlgorithm, m.sig = cbomSignature(s)
	}
	return true
}
