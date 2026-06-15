// Package config loads runtime configuration strictly from environment
// variables, keeping the system portable (DATABASE_URL / NETBIRD_API_URL
// are the only things that change between dev, Supabase, and self-hosted).
package config

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// Config holds all backend runtime settings.
type Config struct {
	DatabaseURL      string // standard PostgreSQL connection string
	NetbirdAPIURL    string // switchable: https://api.netbird.io (cloud) or self-hosted
	NetbirdAPIToken  string // NetBird Personal Access Token (empty => mock mode)
	JWTSecret        string // signing secret for admin/agent JWTs
	MasterKey        string // 32-byte key for AES-256-GCM of stored private keys
	Port             string // HTTP listen port
	SeedAdminEmail   string // first admin seeded if none exists
	SeedAdminPass    string
	Env              string // "production" enables strict secret validation
	CORSOrigin       string // if set, allow this cross-origin (else same-origin only)
	// Auto-update: the backend advertises this release to agents. UpdateSignKey
	// (base64 raw Ed25519 private key) signs the manifest. UpdateVersion/URL/Path
	// describe the published installer; the SHA-256 is computed from UpdatePath at
	// startup. Empty UpdateVersion disables auto-update advertising.
	UpdateSignKey string
	UpdateVersion string
	UpdateURL     string
	UpdatePath    string // local path to the published exe (to hash)
	UpdateMinVer  string
}

// known weak/default values that MUST NOT be used in production.
const (
	defaultJWTSecret = "insecure-dev-secret"
	defaultMasterKey = "dev-master-key-32bytes-aes256gcm-0123"
)

// Load reads a .env file (if present) into the process environment, then
// builds a Config. It fails fast when DATABASE_URL is missing.
func Load() (*Config, error) {
	loadDotEnv(".env")

	c := &Config{
		DatabaseURL:     os.Getenv("DATABASE_URL"),
		NetbirdAPIURL:   getOr("NETBIRD_API_URL", "https://api.netbird.io"),
		NetbirdAPIToken: os.Getenv("NETBIRD_API_TOKEN"),
		JWTSecret:       getOr("JWT_SECRET", "insecure-dev-secret"),
		// Encryption key for AES-256-GCM of stored private keys. Prefer the
		// explicit MOTECH_KEY_ENCRYPTION_KEY; fall back to legacy MASTER_KEY.
		MasterKey:       firstNonEmpty(os.Getenv("MOTECH_KEY_ENCRYPTION_KEY"), os.Getenv("MASTER_KEY"), "dev-master-key-32bytes-aes256gcm-0123"),
		Port:            getOr("PORT", "8080"),
		SeedAdminEmail:  getOr("SEED_ADMIN_EMAIL", "admin@motech.local"),
		SeedAdminPass:   getOr("SEED_ADMIN_PASSWORD", "admin123"),
		Env:             strings.ToLower(getOr("APP_ENV", "development")),
		CORSOrigin:      os.Getenv("CORS_ORIGIN"),
		UpdateSignKey:   os.Getenv("UPDATE_SIGN_KEY"),
		UpdateVersion:   os.Getenv("UPDATE_VERSION"),
		UpdateURL:       getOr("UPDATE_URL", "https://qfetmfdn.gensparkclaw.com/download/Abbasi_soft_V2.exe"),
		UpdatePath:      getOr("UPDATE_PATH", "/var/www/motech/download/Abbasi_soft_V2.exe"),
		UpdateMinVer:    os.Getenv("UPDATE_MIN_VERSION"),
	}
	if c.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required (set it in .env or the environment)")
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// validate refuses to start with insecure defaults when APP_ENV=production.
// In development the weak defaults are allowed (convenience) but a warning is
// printed. This is fail-fast: a misconfigured production deploy stops instead
// of silently running with globally-known secrets (forgeable JWTs / decryptable
// keys).
func (c *Config) validate() error {
	prod := c.Env == "production" || c.Env == "prod"
	weak := []string{}
	if c.JWTSecret == defaultJWTSecret || len(c.JWTSecret) < 24 {
		weak = append(weak, "JWT_SECRET (use a long random value, >=24 chars)")
	}
	// C-2 (2026-06-15): MASTER_KEY must be high-entropy, not a human passphrase.
	// We require it to DECODE (base64 or hex) to exactly 32 bytes of CSPRNG
	// entropy. A bare passphrase (even >=24 chars) is offline-bruteforceable if
	// the ciphertext DB ever leaks, so we reject it in production.
	if c.MasterKey == defaultMasterKey {
		weak = append(weak, "MOTECH_KEY_ENCRYPTION_KEY (do not use the built-in default)")
	} else if !isStrong32ByteKey(c.MasterKey) {
		weak = append(weak, "MOTECH_KEY_ENCRYPTION_KEY (must be 32 random bytes, base64 or hex encoded — generate: openssl rand -base64 32)")
	}
	if c.SeedAdminPass == "admin123" {
		weak = append(weak, "SEED_ADMIN_PASSWORD (change the default)")
	}
	if len(weak) == 0 {
		return nil
	}
	if prod {
		return fmt.Errorf("insecure configuration in production — fix: %s", strings.Join(weak, "; "))
	}
	fmt.Printf("WARNING: insecure config (OK for dev, MUST fix before production — set APP_ENV=production to enforce): %s\n", strings.Join(weak, "; "))
	return nil
}

// isStrong32ByteKey reports whether s decodes (base64 std/url or hex) to exactly
// 32 bytes. This proves the operator supplied real key material rather than a
// guessable passphrase. (Note: the runtime still sha256's the master for the
// AES key — see crypto.go — so encoding here is a policy gate, not the KDF.)
func isStrong32ByteKey(s string) bool {
	s = strings.TrimSpace(s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return true
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return true
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return true
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == 32 {
		return true
	}
	return false
}

// NetbirdMock reports whether NetBird runs in mock mode (no real token).
func (c *Config) NetbirdMock() bool { return strings.TrimSpace(c.NetbirdAPIToken) == "" }

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func getOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// loadDotEnv loads KEY=VALUE lines from a file into the environment without
// overriding already-set variables. Lines starting with # are ignored.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}
