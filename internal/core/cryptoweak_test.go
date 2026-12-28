package core

import "testing"

func TestCryptoWeakness(t *testing.T) {
	weak := []CryptoAsset{
		{Name: "MD5"}, {Name: "HMAC-MD5"}, {Name: "SHA-1"}, {Name: "HMAC-SHA-1"}, {Name: "ECDSA-SHA-1"},
		{Name: "RSA-PKCS1-1.5-SHA-1"}, {Name: "3DES-CBC"}, {Name: "DES"}, {Name: "Blowfish"}, {Name: "RC4"},
		{Name: "AES-128", Mode: "ecb"}, {Name: "AES-ECB"}, {Name: "RSA-1024"}, {Name: "RSA-768 private key"},
		{Name: "DSA-1024"}, {Name: "RSA", Params: "1024"}, {Name: "EC-P-192"}, {Name: "TLS 1.0", Type: "protocol"},
		{Name: "TLS", Type: "protocol", Version: "1.1"},
		{Name: "FFDH-1024"}, {Name: "FFDH-modp1"}, {Name: "FFDH-modp2"}, {Name: "FFDH-modp5"}, {Name: "DH-1536"},
		{Name: "EC-secp192k1"}, {Name: "EC-prime192v2"}, {Name: "EC-sect163k1"}, {Name: "EC-brainpoolP160r1"}, {Name: "ECDSA", Curve: "secp160k1"}, {Name: "EC-B-163"},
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
		{Name: "FFDH-2048"}, {Name: "FFDH-modp14"}, {Name: "FFDH-ffdhe2048"}, {Name: "FFDH"}, {Name: "EC-secp256k1"}, {Name: "EC-secp224r1"}, {Name: "EC-P-521"}, {Name: "EC-brainpoolP256r1"}, {Name: "ECDSA", Curve: "sect233k1"},
		{Name: "SLH-DSA-SHA2-128s"}, {Name: "KMAC-128"}, {Name: "AES-128"},
	}
	for _, a := range strong {
		if w := CryptoWeakness(a); w != "" {
			t.Errorf("%+v: weak (%s)", a, w)
		}
	}
}
