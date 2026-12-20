package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	signatureName       = "MANIFEST.sig"
	signingKeyEnv       = "GRAMSRV_BACKUP_SIGNING_KEY_FILE"
	manifestSignVersion = "1"
	manifestSignAlg     = "hmac-sha256"
	manifestSignPrefix  = "gramsrv-backup-manifest-v1\n"
)

var errManifestSignatureMissing = errors.New("manifest signature missing")

// ManifestSignature is the detached signature written next to MANIFEST.json.
// The key lives outside the bundle; the signature file inside the bundle cannot
// authenticate itself.
type ManifestSignature struct {
	Version   string `json:"version"`
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
}

// loadSigningKey resolves the bundle signing key from the explicit flag path or
// GRAMSRV_BACKUP_SIGNING_KEY_FILE. The key never travels inside the bundle.
func loadSigningKey(path string) ([]byte, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		path = strings.TrimSpace(os.Getenv(signingKeyEnv))
	}
	if path == "" {
		return nil, fmt.Errorf("bundle signing key required: pass -signing-key-file or set %s", signingKeyEnv)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read signing key: %w", err)
	}
	key := bytes.TrimSpace(raw)
	if len(key) < 32 {
		return nil, fmt.Errorf("signing key %s must contain at least 32 bytes", path)
	}
	return key, nil
}

func sha256DataHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func manifestSignatureDigest(data, key []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(manifestSignPrefix))
	mac.Write(data)
	return mac.Sum(nil)
}

// WriteManifestSignature signs the exact serialized manifest bytes.
func WriteManifestSignature(dir string, manifestData, key []byte) error {
	digest := manifestSignatureDigest(manifestData, key)
	signature := ManifestSignature{
		Version:   manifestSignVersion,
		Algorithm: manifestSignAlg,
		Digest:    hex.EncodeToString(digest),
	}
	raw, err := json.MarshalIndent(signature, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest signature: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(filepath.Join(dir, signatureName), raw, 0o600); err != nil {
		return fmt.Errorf("write manifest signature: %w", err)
	}
	return nil
}

// VerifyManifestSignature checks MANIFEST.sig with the operator-held key. It
// must run before any field in the manifest is trusted.
func VerifyManifestSignature(dir string, manifestData, key []byte) error {
	raw, err := os.ReadFile(filepath.Join(dir, signatureName))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: bundle has no %s", errManifestSignatureMissing, signatureName)
	}
	if err != nil {
		return fmt.Errorf("read manifest signature: %w", err)
	}
	var signature ManifestSignature
	if err := json.Unmarshal(raw, &signature); err != nil {
		return fmt.Errorf("parse manifest signature: %w", err)
	}
	if signature.Version != manifestSignVersion || signature.Algorithm != manifestSignAlg {
		return fmt.Errorf("unsupported manifest signature %q/%q", signature.Version, signature.Algorithm)
	}
	got, err := hex.DecodeString(signature.Digest)
	if err != nil || len(got) != sha256.Size {
		return fmt.Errorf("manifest signature digest is malformed")
	}
	want := manifestSignatureDigest(manifestData, key)
	if !hmac.Equal(got, want) {
		return fmt.Errorf("manifest signature verification failed")
	}
	return nil
}

// LoadVerifiedManifest reads MANIFEST.json and authenticates it before parsing
// any field. With allowUnsigned, an unsigned legacy bundle is accepted only
// when MANIFEST.sig is genuinely absent; if the signature file is present but
// the signing key cannot be loaded or the signature is invalid, loading fails.
func LoadVerifiedManifest(dir, keyFile string, allowUnsigned bool) (*Manifest, []byte, bool, error) {
	data, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return nil, nil, false, fmt.Errorf("read manifest: %w", err)
	}
	signed := false
	key, keyErr := loadSigningKey(keyFile)
	if keyErr == nil {
		if err := VerifyManifestSignature(dir, data, key); err != nil {
			if !allowUnsigned || !errors.Is(err, errManifestSignatureMissing) {
				return nil, nil, false, err
			}
		} else {
			signed = true
		}
	} else {
		if !allowUnsigned {
			return nil, nil, false, keyErr
		}
		// A bundle carrying MANIFEST.sig must never be silently downgraded to
		// the unsigned path just because the key could not be loaded.
		if _, statErr := os.Stat(filepath.Join(dir, signatureName)); statErr == nil {
			return nil, nil, false, keyErr
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return nil, nil, false, fmt.Errorf("check manifest signature: %w", statErr)
		}
	}
	manifest, err := ParseManifest(data)
	if err != nil {
		return nil, nil, false, err
	}
	return manifest, data, signed, nil
}

// WriteSignedManifest writes MANIFEST.json and its detached signature.
func WriteSignedManifest(dir string, manifest *Manifest, key []byte) ([]byte, error) {
	path := filepath.Join(dir, manifestName)
	if err := manifest.Write(path); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	if err := WriteManifestSignature(dir, data, key); err != nil {
		return nil, err
	}
	return data, nil
}
