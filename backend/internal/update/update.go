// Package update builds the signed auto-update manifest the backend advertises
// to agents on each heartbeat. The agent verifies the Ed25519 signature (plus
// Authenticode + sha256) before ever executing a downloaded binary.
package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"log"
	"os"
	"strings"
	"sync"
)

// Manifest is the per-release update advertisement (fields folded into the
// heartbeat reply as update_*).
type Manifest struct {
	Version string
	URL     string
	SHA256  string
	Sig     string // base64 Ed25519 over "version|sha256"
	MinVer  string
}

// Signer holds the loaded release manifest (computed once at startup). If the
// release isn't fully configured (no version / no key / unreadable file) it is
// disabled and Advertise returns nil.
type Signer struct {
	mu       sync.RWMutex
	manifest *Manifest
	enabled  bool
}

// New builds a Signer from config values. version/url/path/minVer describe the
// release; signKeyB64 is the base64 raw 32-byte Ed25519 private key. It computes
// the SHA-256 of the file at path and signs version|sha256. Any problem ->
// disabled (logged), never fatal.
func New(version, url, path, minVer, signKeyB64 string) *Signer {
	s := &Signer{}
	version = strings.TrimSpace(version)
	signKeyB64 = strings.TrimSpace(signKeyB64)
	if version == "" || signKeyB64 == "" || path == "" {
		log.Printf("auto-update: disabled (version/key/path not all set)")
		return s
	}
	seed, err := base64.StdEncoding.DecodeString(signKeyB64)
	if err != nil || len(seed) != ed25519.SeedSize {
		log.Printf("auto-update: disabled (bad UPDATE_SIGN_KEY: must be base64 of 32 raw bytes)")
		return s
	}
	data, err := os.ReadFile(path)
	if err != nil {
		log.Printf("auto-update: disabled (cannot read %s: %v)", path, err)
		return s
	}
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])

	priv := ed25519.NewKeyFromSeed(seed)
	msg := []byte(version + "|" + shaHex)
	sig := ed25519.Sign(priv, msg)

	s.manifest = &Manifest{
		Version: version,
		URL:     url,
		SHA256:  shaHex,
		Sig:     base64.StdEncoding.EncodeToString(sig),
		MinVer:  strings.TrimSpace(minVer),
	}
	s.enabled = true
	log.Printf("auto-update: advertising version %s (sha256 %s…)", version, shaHex[:12])
	return s
}

// Advertise returns the manifest fields to fold into a heartbeat reply, or nil
// when auto-update is disabled.
func (s *Signer) Advertise() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.enabled || s.manifest == nil {
		return nil
	}
	m := map[string]any{
		"update_version":  s.manifest.Version,
		"update_url":      s.manifest.URL,
		"update_sha256":   s.manifest.SHA256,
		"update_sig":      s.manifest.Sig,
	}
	if s.manifest.MinVer != "" {
		m["update_min_version"] = s.manifest.MinVer
	}
	return m
}

// Enabled reports whether auto-update advertising is active.
func (s *Signer) Enabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.enabled
}
