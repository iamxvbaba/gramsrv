package paymentproviders

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strings"
)

// rsaSignSHA256 returns the base64 PKCS#1 v1.5 signature of msg.
func rsaSignSHA256(key *rsa.PrivateKey, msg []byte) (string, error) {
	digest := sha256.Sum256(msg)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// rsaVerifySHA256 checks a base64 PKCS#1 v1.5 signature of msg.
func rsaVerifySHA256(key *rsa.PublicKey, msg, signature []byte) bool {
	digest := sha256.Sum256(msg)
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) == nil
}

// decodeKeyMaterial accepts a base64-encoded PEM/DER blob or a raw PEM string.
func decodeKeyMaterial(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty key")
	}
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && len(decoded) > 0 {
		return decoded, nil
	}
	return []byte(raw), nil
}

func rsaPrivateKeyFromSetting(raw string) (*rsa.PrivateKey, error) {
	material, err := decodeKeyMaterial(raw)
	if err != nil {
		return nil, err
	}
	der := material
	if block, _ := pem.Decode(material); block != nil {
		der = block.Bytes
	}
	if key, err := x509.ParsePKCS1PrivateKey(der); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("not an RSA private key")
	}
	return key, nil
}

func rsaPublicKeyFromSetting(raw string) (*rsa.PublicKey, error) {
	material, err := decodeKeyMaterial(raw)
	if err != nil {
		return nil, err
	}
	der := material
	if block, _ := pem.Decode(material); block != nil {
		der = block.Bytes
	}
	if key, err := x509.ParsePKIXPublicKey(der); err == nil {
		if rsaKey, ok := key.(*rsa.PublicKey); ok {
			return rsaKey, nil
		}
	}
	if cert, err := x509.ParseCertificate(der); err == nil {
		if rsaKey, ok := cert.PublicKey.(*rsa.PublicKey); ok {
			return rsaKey, nil
		}
	}
	if key, err := x509.ParsePKCS1PublicKey(der); err == nil {
		return key, nil
	}
	return nil, fmt.Errorf("not an RSA public key")
}
