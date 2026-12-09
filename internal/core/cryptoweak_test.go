package core

import "testing"

func TestCryptoWeakness(t *testing.T) {
	weak := []CryptoAsset{
		{Name: "MD5"}, {Name: "HMAC-MD5"}, {Name: "SHA-1"}, {Name: "HMAC-SHA-1"}, {Name: "ECDSA-SHA-1"},
		{Name: "RSA-PKCS1-1.5-SHA-1"}, {Name: "3DES-CBC"}, {Name: "DES"}, {Name: "Blowfish"}, {Name: "RC4"},
		{Name: "AES-128", Mode: "ecb"}, {Name: "AES-ECB"}, {Name: "RSA-1024"}, {Name: "RSA-768 private key"},
		{Name: "DSA-1024"}, {Name: "RSA", Params: "1024"}, {Name: "EC-P-192"}, {Name: "TLS 1.0", Type: "protocol"},
		{Name: "TLS", Type: "protocol", Version: "1.1"},
	}
	for _, a := range weak {
		if CryptoWeakness(a) == "" {
			t.Errorf("%+v: not weak", a)
		}
	}
	strong := []CryptoAsset{
		{Name: "SHA-256"}, {Name: "SHA-512/224"}, {Name: "SHA3-256"}, {Name: "AES-256-GCM"}, {Name: "RSA-2048"},
		{Name: "RSA-PSS-4096 public key"}, {Name: "RSA-OAEP-SHA-256"}, {Name: "EC-P-256"}, {Name: "Ed25519"},
		{Name: "TLS 1.2", Type: "protocol"}, {Name: "SHA1PRNG"}, {Name: "ML-KEM-768"}, {Name: "ECDSA-P-384-SHA-384"},
		{Name: "RSA", Params: "4096"}, {Name: "HKDF-SHA-256"},
	}
	for _, a := range strong {
		if w := CryptoWeakness(a); w != "" {
			t.Errorf("%+v: weak (%s)", a, w)
		}
	}
}
