package agent

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// RunApplyUpdate parses the --apply-update helper arguments and performs the swap.
// Args is os.Args[1:] starting with "--apply-update". It logs to the agent log.
func RunApplyUpdate(args []string) {
	logToFileForUpdate()
	var parentPID int
	var target, staged string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--parent-pid":
			if i+1 < len(args) {
				parentPID, _ = strconv.Atoi(args[i+1])
				i++
			}
		case "--target":
			if i+1 < len(args) {
				target = args[i+1]
				i++
			}
		case "--staged":
			if i+1 < len(args) {
				staged = args[i+1]
				i++
			}
		}
	}
	log.Printf("RunApplyUpdate: parent=%d target=%s staged=%s", parentPID, target, staged)
	ApplyUpdateSwap(parentPID, target, staged)
}

// logToFileForUpdate points logging at the agent log file (best-effort).
func logToFileForUpdate() {
	if lf, err := os.OpenFile(filepath.Join(filepath.Dir(statePath()), "agent.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		log.SetOutput(lf)
	}
}

// updateManifest is what the backend advertises (via heartbeat reply) about the
// desired agent release. All fields must be present + valid for an update to
// proceed.
type updateManifest struct {
	Version string // target version, e.g. "2.1.0"
	URL     string // HTTPS URL to the new exe
	SHA256  string // hex sha256 of the exe bytes
	Sig     string // base64 Ed25519 signature over "version|sha256"
	MinVer  string // refuse to run below this (anti-downgrade), optional
}

// manifestFromCommands extracts an update manifest from a heartbeat reply, or
// nil if the backend isn't advertising an update.
func manifestFromCommands(cmds map[string]any) *updateManifest {
	get := func(k string) string { s, _ := cmds[k].(string); return strings.TrimSpace(s) }
	m := &updateManifest{
		Version: get("update_version"),
		URL:     get("update_url"),
		SHA256:  get("update_sha256"),
		Sig:     get("update_sig"),
		MinVer:  get("update_min_version"),
	}
	if m.Version == "" || m.URL == "" || m.SHA256 == "" || m.Sig == "" {
		return nil
	}
	return m
}

// parseVer turns "2.1.0" into comparable ints. Returns nil on bad input.
func parseVer(v string) []int {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if v == "" || v == "dev" {
		return nil
	}
	parts := strings.Split(v, ".")
	out := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil
		}
		out[i] = n
	}
	return out
}

// verCmp returns -1/0/1 comparing a<b / a==b / a>b. Missing trailing parts = 0.
func verCmp(a, b []int) int {
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	return 0
}

// shouldUpdate decides whether the manifest's version is a valid upgrade over
// the currently-running Version. It refuses: unversioned dev builds, equal/older
// targets, and (if MinVer set) targets below the floor.
func shouldUpdate(m *updateManifest) (bool, string) {
	cur := parseVer(Version)
	if cur == nil {
		return false, "current build is unversioned (dev) — auto-update disabled"
	}
	tgt := parseVer(m.Version)
	if tgt == nil {
		return false, "manifest version invalid: " + m.Version
	}
	if verCmp(tgt, cur) <= 0 {
		return false, "target " + m.Version + " is not newer than " + Version
	}
	if mv := parseVer(m.MinVer); mv != nil && verCmp(tgt, mv) < 0 {
		return false, "target below min_version (anti-downgrade)"
	}
	return true, ""
}

// verifyManifestSig checks the backend's Ed25519 signature over "version|sha256".
func verifyManifestSig(m *updateManifest) error {
	pub, err := base64.StdEncoding.DecodeString(updateSignPubKeyB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("bad embedded update public key")
	}
	sig, err := base64.StdEncoding.DecodeString(m.Sig)
	if err != nil {
		return fmt.Errorf("bad signature encoding")
	}
	msg := []byte(m.Version + "|" + strings.ToLower(m.SHA256))
	if !ed25519.Verify(ed25519.PublicKey(pub), msg, sig) {
		return fmt.Errorf("manifest signature verification FAILED (backend did not authorize this update)")
	}
	return nil
}

// downloadAndVerify downloads the new exe to a staging path, verifies its SHA-256
// against the manifest, and returns the staged file path. The caller must also
// verify the OS code signature (Authenticode on Windows) before executing.
func (a *Agent) downloadAndVerify(m *updateManifest, stageDir string) (string, error) {
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", err
	}
	part := filepath.Join(stageDir, "motech-connect-"+m.Version+".exe.part")
	final := filepath.Join(stageDir, "motech-connect-"+m.Version+".exe")

	// HTTPS-only: refuse plain http so a MITM can't feed us a binary.
	if !strings.HasPrefix(strings.ToLower(m.URL), "https://") {
		return "", fmt.Errorf("refusing non-HTTPS update url")
	}

	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(m.URL)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download http %d", resp.StatusCode)
	}

	f, err := os.Create(part)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		f.Close()
		os.Remove(part)
		return "", fmt.Errorf("write staged: %w", err)
	}
	f.Close()

	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, m.SHA256) {
		os.Remove(part)
		return "", fmt.Errorf("sha256 mismatch: got %s want %s", got, m.SHA256)
	}
	// Only after a fully-verified download do we promote .part -> .exe.
	if err := os.Rename(part, final); err != nil {
		os.Remove(part)
		return "", fmt.Errorf("promote staged: %w", err)
	}
	return final, nil
}

// maybeSelfUpdate is the entry point called from applyCommands on each heartbeat.
// It is a no-op unless the backend advertises a strictly-newer, properly-signed
// release. All verification happens before any new code is executed.
func (a *Agent) maybeSelfUpdate(cmds map[string]any) {
	m := manifestFromCommands(cmds)
	if m == nil {
		return
	}
	if ok, why := shouldUpdate(m); !ok {
		// quiet: this is the normal case every heartbeat once up-to-date
		if why != "" && parseVer(Version) != nil && parseVer(m.Version) != nil {
			log.Printf("update: skip (%s)", why)
		}
		return
	}
	log.Printf("update: %s -> %s available; verifying", Version, m.Version)

	// (1) backend authorization signature over version|sha256
	if err := verifyManifestSig(m); err != nil {
		log.Printf("update: REJECT — %v", err)
		return
	}
	// (2) download + sha256 integrity
	stageDir := filepath.Join(filepath.Dir(statePath()), "update")
	staged, err := a.downloadAndVerify(m, stageDir)
	if err != nil {
		log.Printf("update: download/verify failed: %v", err)
		return
	}
	// (3) OS code-signature (Authenticode on Windows; no-op elsewhere) + swap.
	if err := a.verifyAndApplyUpdate(staged, m.Version); err != nil {
		log.Printf("update: apply failed: %v", err)
		return
	}
}
