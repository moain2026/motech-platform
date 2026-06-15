package agent

// Version is the agent's build version. It is the single source of truth for
// "what am I running" and is compared against the backend's advertised latest
// version to decide whether to self-update.
//
// It is injected at build time via ldflags:
//
//	go build -ldflags="-X motech-platform/agent/internal/agent.Version=2.1.0" ...
//
// Default "dev" means an unversioned/local build, which never auto-updates.
var Version = "dev"

// updateSignPubKeyB64 is the base64 (raw 32-byte) Ed25519 PUBLIC key used to
// verify the backend's signature over an update manifest. The matching PRIVATE
// key lives only in the backend (.env UPDATE_SIGN_KEY). This is an independent
// trust root from the Authenticode code-signing cert: the Authenticode cert
// proves "Al-Abbasi built this exe", this key proves "the Motech backend
// authorized this exact hash for this fleet". Both must pass before an update
// runs.
const updateSignPubKeyB64 = "3AYA6srLbAI1TKZoHnjSJ4lN0MJL5hHT5nGTKBh6eXQ="
