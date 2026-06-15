package agent

import "testing"

func TestManifestSigAndVersion(t *testing.T) {
	// Real values produced by the live backend (version 2.0.0).
	m := &updateManifest{
		Version: "2.0.0",
		URL:     "https://qfetmfdn.gensparkclaw.com/download/Abbasi_soft_V2.exe",
		SHA256:  "a7d13995cf615c1adb5c81a0c14b654af36d76f154d9319c7d9d3a0fa9e47216",
		Sig:     "KH1BoefwJxj8B9AvwEN1gDVWCozkGiwaVdz4IuYw6OBOs8CXoQ2fQU5cfxzPsaC1r6MqFV9+C67odLPTwoyvCg==",
	}
	if err := verifyManifestSig(m); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	// Tamper: flip the version -> signature must fail.
	bad := *m
	bad.Version = "9.9.9"
	if err := verifyManifestSig(&bad); err == nil {
		t.Fatal("tampered manifest accepted (should reject)")
	}
	// Version compare: from 1.0.0, 2.0.0 is an upgrade.
	Version = "1.0.0"
	if ok, why := shouldUpdate(m); !ok {
		t.Fatalf("should update 1.0.0->2.0.0 but: %s", why)
	}
	// Same version -> no update.
	Version = "2.0.0"
	if ok, _ := shouldUpdate(m); ok {
		t.Fatal("should NOT update 2.0.0->2.0.0")
	}
	// dev build -> never updates.
	Version = "dev"
	if ok, _ := shouldUpdate(m); ok {
		t.Fatal("dev build must not auto-update")
	}
}
