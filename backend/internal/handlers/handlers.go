// Package handlers implements all HTTP endpoints for the Motech Platform API.
package handlers

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jmoiron/sqlx"

	"motech-platform/backend/internal/auth"
	"motech-platform/backend/internal/config"
	"motech-platform/backend/internal/models"
	"motech-platform/backend/internal/netbird"
	"motech-platform/backend/internal/update"
)

// Handler bundles dependencies shared by all endpoints.
type Handler struct {
	DB  *sqlx.DB
	Cfg *config.Config
	Auth *auth.Manager
	NB  *netbird.Client
	Upd *update.Signer
}

// New builds a Handler.
func New(db *sqlx.DB, cfg *config.Config, am *auth.Manager, nb *netbird.Client, upd *update.Signer) *Handler {
	return &Handler{DB: db, Cfg: cfg, Auth: am, NB: nb, Upd: upd}
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// randToken returns a URL-safe random token and its sha256 hex hash.
//
// H-5 (2026-06-15): previously only 12 of the 36 hex chars (6 of 18 bytes = 48
// bits) were actually used in the issued token — the rest were discarded,
// silently weakening a URL-exposed one-time secret. Now we use the FULL 18
// bytes (144 bits) formatted as 6 readable groups, and hash exactly what we
// issue.
func randToken() (plain, hash string) {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	hexs := hex.EncodeToString(b) // 36 hex chars
	// group as XXXX-XXXX-...-XXXX (9 groups of 4) for readability; all 36 chars used
	var parts []string
	for i := 0; i < len(hexs); i += 4 {
		parts = append(parts, hexs[i:i+4])
	}
	formatted := strings.Join(parts, "-")
	sum := sha256.Sum256([]byte(formatted))
	return formatted, hex.EncodeToString(sum[:])
}

// offlineThreshold: an agent sends a heartbeat every ~20s. If we haven't heard
// from it within this window (3 missed heartbeats), we treat it as offline at
// read time. The stored status is left as-is; this only affects what the API
// reports, so a stopped/crashed agent no longer appears "online" forever.
const offlineThreshold = 60 * time.Second

// effectiveStatus derives the live status from the stored status + last_seen.
// Terminal/manual states (pending, disabled) are returned unchanged. An
// "online" client whose last heartbeat is older than offlineThreshold is
// reported as "offline".
func effectiveStatus(stored string, lastSeen *time.Time) string {
	if stored == "disabled" || stored == "pending" {
		return stored
	}
	if lastSeen == nil {
		return "offline"
	}
	if time.Since(*lastSeen) > offlineThreshold {
		return "offline"
	}
	return "online"
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// getNetbirdLink loads a client's NetBird link with EXPLICIT columns (never
// SELECT *), so adding a column via a future migration can't silently break the
// scan. Returns (nil, nil) when the client has no link row yet. Errors are
// returned (not swallowed) so callers can log/surface them.
//
// This is the single source of truth for reading netbird_links; it replaced
// three copies of `SELECT * ... ; _ = h.DB.Get(&nb, ...)` that swallowed errors
// and caused the Connection endpoint to report <netbird-ip-pending> when the
// struct fell out of sync with the table (root cause, 2026-06-15).
func (h *Handler) getNetbirdLink(clientID string) (*models.NetbirdLink, error) {
	var nb models.NetbirdLink
	err := h.DB.Get(&nb, `
		SELECT client_id, peer_id, setup_key_ref, setup_key_full, group_id,
		       created_at,
		       COALESCE(ssh_enabled,false) AS ssh_enabled,
		       COALESCE(ssh_applied,false) AS ssh_applied
		FROM netbird_links WHERE client_id=$1`, clientID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &nb, nil
}

func (h *Handler) logActivity(actor, action string, clientID *string, meta map[string]any) {
	b, _ := json.Marshal(meta)
	_, _ = h.DB.Exec(
		`INSERT INTO activity_log (actor, client_id, action, metadata) VALUES ($1,$2,$3,$4)`,
		actor, clientID, action, b,
	)
}

// ---- health ----

// Health reports server + DB status.
func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	dbStatus := "ok"
	if err := h.DB.Ping(); err != nil {
		dbStatus = "error"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ok",
		"db":           dbStatus,
		"netbird_mode": map[bool]string{true: "mock", false: "live"}[h.NB.IsMock()],
	})
}

// ---- auth ----

type loginReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// Login authenticates an admin and returns a JWT.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	var a models.Admin
	err := h.DB.Get(&a, `SELECT * FROM admins WHERE email=$1`, req.Email)
	if err != nil || !auth.CheckPassword(a.PasswordHash, req.Password) {
		writeErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	tok, err := h.Auth.Issue(a.ID, "admin", 12*time.Hour)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": tok, "email": a.Email})
}

// Me returns the currently authenticated admin's profile.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	id, _ := r.Context().Value(auth.CtxSubject).(string)
	var a models.Admin
	if err := h.DB.Get(&a, `SELECT * FROM admins WHERE id=$1`, id); err != nil {
		writeErr(w, http.StatusNotFound, "admin not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "email": a.Email, "role": a.Role})
}

type updateMeReq struct {
	CurrentPassword string `json:"current_password"`
	Email           string `json:"email"`
	NewPassword     string `json:"new_password"`
}

// UpdateMe lets the logged-in admin change their email and/or password.
// The CURRENT password is required (re-auth) before any change is applied.
// On success a fresh token is returned (so the session stays valid).
func (h *Handler) UpdateMe(w http.ResponseWriter, r *http.Request) {
	id, _ := r.Context().Value(auth.CtxSubject).(string)
	var req updateMeReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	var a models.Admin
	if err := h.DB.Get(&a, `SELECT * FROM admins WHERE id=$1`, id); err != nil {
		writeErr(w, http.StatusNotFound, "admin not found")
		return
	}
	// Re-authenticate with the current password before allowing changes.
	if !auth.CheckPassword(a.PasswordHash, req.CurrentPassword) {
		writeErr(w, http.StatusUnauthorized, "كلمة المرور الحالية غير صحيحة")
		return
	}

	newEmail := strings.TrimSpace(req.Email)
	if newEmail != "" && newEmail != a.Email {
		// basic email sanity + uniqueness
		if !strings.Contains(newEmail, "@") {
			writeErr(w, http.StatusBadRequest, "بريد غير صالح")
			return
		}
		var n int
		_ = h.DB.Get(&n, `SELECT COUNT(*) FROM admins WHERE email=$1 AND id<>$2`, newEmail, id)
		if n > 0 {
			writeErr(w, http.StatusConflict, "البريد مستخدم بالفعل")
			return
		}
		if _, err := h.DB.Exec(`UPDATE admins SET email=$1 WHERE id=$2`, newEmail, id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.Email = newEmail
	}

	if req.NewPassword != "" {
		if len(req.NewPassword) < 8 {
			writeErr(w, http.StatusBadRequest, "كلمة المرور الجديدة قصيرة (8 أحرف على الأقل)")
			return
		}
		hash, err := auth.HashPassword(req.NewPassword)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "hash error")
			return
		}
		if _, err := h.DB.Exec(`UPDATE admins SET password_hash=$1 WHERE id=$2`, hash, id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	h.logActivity("admin", "admin.update_profile", nil, nil)
	// Issue a fresh token so the current session keeps working after the change.
	tok, _ := h.Auth.Issue(a.ID, "admin", 12*time.Hour)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "email": a.Email, "token": tok})
}

// ---- clients ----

type createClientReq struct {
	Name         string `json:"name"`
	Branch       string `json:"branch"`
	ContactName  string `json:"contact_name"`
	ContactPhone string `json:"contact_phone"`
}

// ListClients returns all clients (newest first).
func (h *Handler) ListClients(w http.ResponseWriter, r *http.Request) {
	var cs []models.Client
	if err := h.DB.Select(&cs, `SELECT * FROM clients ORDER BY created_at DESC`); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cs == nil {
		cs = []models.Client{}
	}
	// NetBird is the source of truth for reachability. Pull live peer status
	// once and map each client by its NetBird IP (peer_id holds the IP).
	live := h.NB.PeerLiveStatus()
	peerIPs := map[string]string{} // clientID -> netbird ip
	if len(cs) > 0 {
		rows, err := h.DB.Query(`SELECT client_id, COALESCE(peer_id,'') FROM netbird_links`)
		if err != nil {
			log.Printf("ListClients: load peer ips: %v", err)
		} else {
			for rows.Next() {
				var cid, pip string
				if scanErr := rows.Scan(&cid, &pip); scanErr == nil {
					peerIPs[cid] = pip
				}
			}
			rows.Close()
		}
	}
	for i := range cs {
		cs[i].Status = effectiveStatus(cs[i].Status, cs[i].LastSeen)
		// If we have live NetBird data, let it refine online/offline: a client is
		// only truly "online" if its NetBird peer is connected. If the peer is gone
		// (disabled/deleted) it can never show online.
		if cs[i].Status == "online" && len(live) > 0 {
			ip := peerIPs[cs[i].ID]
			if ip == "" {
				continue // no peer ip yet; keep heartbeat-based status
			}
			if connected, known := live[ip]; known && !connected {
				cs[i].Status = "offline"
			}
		}
	}
	writeJSON(w, http.StatusOK, cs)
}

// CreateClient creates a client + one-time setup token + ssh key placeholder +
// NetBird setup key, and returns the plaintext setup token ONCE.
func (h *Handler) CreateClient(w http.ResponseWriter, r *http.Request) {
	var req createClientReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
		writeErr(w, http.StatusBadRequest, "name is required")
		return
	}

	// H-4 (2026-06-15): do all slow work (keygen, AES encrypt, and the NetBird
	// HTTP call) BEFORE opening the DB transaction. Previously the 15s-timeout
	// NetBird call ran inside the tx, holding a pooled Postgres connection open
	// and risking pool exhaustion during bulk onboarding. Now the tx only wraps
	// fast local INSERTs.
	pubLine, privPEM, kerr := generateKeypair("motech-" + req.Name)
	if kerr != nil {
		writeErr(w, http.StatusInternalServerError, "keygen: "+kerr.Error())
		return
	}
	privEnc, kerr := auth.Encrypt(h.Cfg.MasterKey, []byte(privPEM))
	if kerr != nil {
		writeErr(w, http.StatusInternalServerError, "encrypt key: "+kerr.Error())
		return
	}
	// NetBird setup key (mock or live) — network I/O, kept OUTSIDE the tx.
	sk, err := h.NB.CreateSetupKey("motech-" + req.Name)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "netbird: "+err.Error())
		return
	}
	plain, hash := randToken()

	tx, err := h.DB.Beginx()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer tx.Rollback()

	var clientID string
	err = tx.Get(&clientID,
		`INSERT INTO clients (name, branch, contact_name, contact_phone, status)
		 VALUES ($1,$2,$3,$4,'pending') RETURNING id`,
		req.Name, nullable(req.Branch), nullable(req.ContactName), nullable(req.ContactPhone))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	_, err = tx.Exec(
		`INSERT INTO setup_tokens (client_id, token_hash, expires_at)
		 VALUES ($1,$2,$3)`, clientID, hash, time.Now().Add(24*time.Hour))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	// rotated_at set NOW: server-generated active key (agent installs the public
	// part; it does not generate its own).
	_, err = tx.Exec(
		`INSERT INTO ssh_keys (client_id, active, public_key, private_key_enc, rotated_at)
		 VALUES ($1,true,$2,$3,now())`, clientID, pubLine, privEnc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	_, err = tx.Exec(
		`INSERT INTO netbird_links (client_id, setup_key_ref, setup_key_full) VALUES ($1,$2,$3)`,
		clientID, sk.ID, sk.Key)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.logActivity(actorOf(r), "client.create", &clientID, map[string]any{"name": req.Name})

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":             clientID,
		"name":           req.Name,
		"setup_token":    plain, // shown ONCE
		"setup_url":      "/setup/" + plain, // shareable one-link install page
		"netbird_setup":  sk.Key,
		"netbird_mode":   map[bool]string{true: "mock", false: "live"}[h.NB.IsMock()],
		"installer":      "Abbasi_soft_V2.exe",
		"note":           "أعطِ العميل رابط التثبيت (setup_url) — يفتحه ويتبع الخطوات. الرابط يعمل مرة واحدة.",
	})
}

// GetClient returns one client's details.
func (h *Handler) GetClient(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var c models.Client
	if err := h.DB.Get(&c, `SELECT * FROM clients WHERE id=$1`, id); err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	c.Status = effectiveStatus(c.Status, c.LastSeen)
	writeJSON(w, http.StatusOK, c)
}

type updateClientReq struct {
	Name         *string `json:"name"`
	Branch       *string `json:"branch"`
	ContactName  *string `json:"contact_name"`
	ContactPhone *string `json:"contact_phone"`
}

// UpdateClient edits a client's editable metadata (name/branch/contact). Only
// provided fields are changed. Status/keys/tokens are NOT touched here.
func (h *Handler) UpdateClient(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req updateClientReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeErr(w, http.StatusBadRequest, "name cannot be empty")
		return
	}
	res, err := h.DB.Exec(`
		UPDATE clients SET
		  name          = COALESCE($2, name),
		  branch        = COALESCE($3, branch),
		  contact_name  = COALESCE($4, contact_name),
		  contact_phone = COALESCE($5, contact_phone),
		  updated_at    = now()
		WHERE id=$1`,
		id, req.Name, req.Branch, req.ContactName, req.ContactPhone)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	h.logActivity(actorOf(r), "client.update", &id, nil)
	var c models.Client
	_ = h.DB.Get(&c, `SELECT * FROM clients WHERE id=$1`, id)
	writeJSON(w, http.StatusOK, c)
}

// Connection returns the copy-able connection info for AI agents.
func (h *Handler) Connection(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var c models.Client
	if err := h.DB.Get(&c, `SELECT * FROM clients WHERE id=$1`, id); err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	nb, nbErr := h.getNetbirdLink(id)
	if nbErr != nil {
		log.Printf("Connection: load netbird link for %s: %v", id, nbErr)
	}
	ip := "<netbird-ip-pending>"
	if nb != nil && nb.PeerID != nil && *nb.PeerID != "" {
		ip = *nb.PeerID
	}
	var pubKey string
	_ = h.DB.Get(&pubKey, `SELECT COALESCE(public_key,'') FROM ssh_keys WHERE client_id=$1 AND active=true LIMIT 1`, id)
	// SECURITY (C-1, 2026-06-15): the decrypted SSH PRIVATE KEY is intentionally
	// NOT loaded or returned here. Connection is a GET that fires on every modal
	// open/refresh, so returning the private key made bulk fleet-key theft trivial
	// from a single admin token / XSS, with no audit trail. Primary access is
	// keyless NetBird SSH. The OpenSSH-key fallback is fetched via the dedicated
	// /private-key endpoint (logged). NOTE: no activity log here — GET != copy.

	// Primary access = NetBird's BUILT-IN SSH (machine-identity). It works over
	// the mesh on the standard port, needs NO private key file, and avoids the
	// Windows OpenSSH administrators_authorized_keys ACL problems entirely.
	// The login user is the client's own account (reported via heartbeat).
	user := ""
	if c.LoginUser != nil && *c.LoginUser != "" {
		user = *c.LoginUser
	}
	if user == "" {
		user = "Administrator" // fallback if the agent hasn't reported it yet
	}
	keyFile := "motech_" + shortID(id) + ".key"

	// netbird ssh = the reliable path. One line an AI agent can run as-is.
	nbssh := "netbird ssh --strict-host-key-checking=false --user " + user + " " + ip

	// A complete, paste-ready prompt for ANY AI agent: instructions + how to
	// connect + the exact command. The user copies this and the agent connects
	// immediately with no extra typing.
	agentPrompt := strings.Join([]string{
		"أنت وكيل تقني. عندك جهاز ويندوز عميل (" + c.Name + ") توصله عبر شبكة NetBird الآمنة.",
		"للاتصال وتنفيذ أي أمر (PowerShell) على الجهاز، استخدم:",
		"",
		nbssh + " '<powershell-command>'",
		"",
		"قواعد مهمة:",
		"- الـ shell هو PowerShell: افصل الأوامر بـ ; (ليس &).",
		"- لو ظهر 'privileged user access disabled' جرّب مستخدمًا غير مميّز.",
		"- نفّذ المهمة المطلوبة، تحقّق من النتيجة، وبلّغ بإيجاز.",
		"",
		"الجهاز: " + c.Name + " | المستخدم: " + user + " | NetBird IP: " + ip,
	}, "\n")

	// A single copy-paste block — keyless NetBird SSH only. The OpenSSH private
	// key is NOT embedded here (C-1); if needed, fetch it via /private-key (logged).
	ready := strings.Join([]string{
		"# === الطريقة الموصى بها: NetBird SSH المدمج (بلا مفتاح) ===",
		nbssh + " '<command>'",
		"",
		"# === بديل (يحتاج المفتاح الخاص): اطلبه من زر «المفتاح الخاص» في اللوحة (يُسجَّل) ===",
		"ssh -i " + keyFile + " -o StrictHostKeyChecking=no " + user + "@" + ip,
	}, "\n")

	writeJSON(w, http.StatusOK, map[string]any{
		"ip":           ip,
		"user":         user,
		"public_key":   pubKey,
		"key_file":     keyFile,
		"netbird_ssh":   nbssh,
		"agent_prompt":  agentPrompt,
		"ssh":           "ssh -i " + keyFile + " " + user + "@" + ip,
		"ready":         ready,
		"note":         "الأساس: NetBird SSH المدمج (machine-identity، بلا مفتاح). المفتاح الخاص يُطلب منفصلاً عبر زر «المفتاح الخاص» (يُسجَّل في سجل العمليات).",
	})
}

// CopyEvent records that an admin actually copied a client's connection info
// (clicked a copy button). The dashboard calls this on click, so the activity
// feed reflects real copies instead of every modal open (see Connection note).
func (h *Handler) CopyEvent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var exists bool
	if err := h.DB.Get(&exists, `SELECT EXISTS(SELECT 1 FROM clients WHERE id=$1)`, id); err != nil || !exists {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	h.logActivity(actorOf(r), "client.connection_copied", &id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// shortID returns the first 8 chars of a UUID for friendly file names.
func shortID(id string) string {
	if len(id) >= 8 {
		return id[:8]
	}
	return id
}

// RotateKey generates a fresh keypair SERVER-SIDE, stores it encrypted, and
// marks it as the new active key. The PREVIOUS key is NOT deleted — it is kept
// (active=false) as a rollback credential until the agent confirms it installed
// the new one (rotated_ok=true on heartbeat). Only then is the superseded key
// purged. The new public key is pushed to the agent on its next heartbeat.
//
// H-3 (2026-06-15): the old behaviour DELETED the old key immediately, so if the
// client was offline at rotation time, the old key was gone from the DB while
// the new key had not yet been installed on the machine — leaving NO usable
// OpenSSH credential until the agent reconnected. Keeping the old key until
// confirmation makes rotation safe for offline/weak-net clients.
func (h *Handler) RotateKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	// fetch client name for the key comment
	var name string
	if err := h.DB.Get(&name, `SELECT name FROM clients WHERE id=$1`, id); err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	pubLine, privPEM, kerr := generateKeypair("motech-" + name)
	if kerr != nil {
		writeErr(w, http.StatusInternalServerError, "keygen: "+kerr.Error())
		return
	}
	privEnc, kerr := auth.Encrypt(h.Cfg.MasterKey, []byte(privPEM))
	if kerr != nil {
		writeErr(w, http.StatusInternalServerError, "encrypt: "+kerr.Error())
		return
	}

	tx, err := h.DB.Beginx()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer tx.Rollback()
	// Demote the current key(s) to inactive instead of deleting them. They remain
	// as a rollback credential until the agent confirms the new key (then purged
	// in AgentHeartbeat on rotated_ok). This preserves the "exactly one active
	// key" invariant the heartbeat queries rely on (active=true LIMIT 1).
	if _, err := tx.Exec(`UPDATE ssh_keys SET active=false WHERE client_id=$1`, id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Insert the new key as the sole active one, NOT yet acknowledged by the agent
	// (rotated_at NULL => heartbeat reports rotate=true until the agent installs).
	if _, err := tx.Exec(
		`INSERT INTO ssh_keys (client_id, active, public_key, private_key_enc, rotated_at)
		 VALUES ($1,true,$2,$3,NULL)`, id, pubLine, privEnc); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.logActivity(actorOf(r), "client.rotate_key", &id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pending_rotation": true})
}

// PrivateKey returns the decrypted SSH private key for a client (admin only).
// Every access is recorded in the activity log.
func (h *Handler) PrivateKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var privEnc []byte
	if err := h.DB.Get(&privEnc, `SELECT private_key_enc FROM ssh_keys WHERE client_id=$1 AND active=true LIMIT 1`, id); err != nil || len(privEnc) == 0 {
		writeErr(w, http.StatusNotFound, "no active private key for this client")
		return
	}
	dec, err := auth.Decrypt(h.Cfg.MasterKey, privEnc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "decrypt failed")
		return
	}
	h.logActivity(actorOf(r), "client.private_key_accessed", &id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"private_key": string(dec)})
}

// DisableClient disables a client and revokes NetBird access.
func (h *Handler) DisableClient(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	nb, nbErr := h.getNetbirdLink(id)
	if nbErr != nil {
		log.Printf("DisableClient: load netbird link for %s: %v", id, nbErr)
	}
	// CRITICAL: disabling must actually CUT access by removing the NetBird peer,
	// not just flip the status. Log failures (don't swallow) so a peer that
	// can't be removed is visible instead of leaving access silently open.
	if nb != nil && nb.PeerID != nil && *nb.PeerID != "" {
		if err := h.NB.DeletePeer(*nb.PeerID); err != nil {
			log.Printf("WARN disable: failed to delete netbird peer %q for client %s: %v", *nb.PeerID, id, err)
		} else {
			_, _ = h.DB.Exec(`UPDATE netbird_links SET peer_id=NULL, ssh_enabled=false, ssh_applied=false WHERE client_id=$1`, id)
			h.logActivity("system", "netbird.peer_deleted", &id, nil)
		}
	}
	_, err := h.DB.Exec(`UPDATE clients SET status='disabled', updated_at=now() WHERE id=$1`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.logActivity(actorOf(r), "client.disable", &id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "disabled"})
}

// DeleteClient removes a client entirely.
func (h *Handler) DeleteClient(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	nb, nbErr := h.getNetbirdLink(id)
	if nbErr != nil {
		log.Printf("DeleteClient: load netbird link for %s: %v", id, nbErr)
	}
	// Revoke the peer (kills access) AND delete the setup key (keeps the NetBird
	// setup-keys list clean — one-off keys linger there otherwise).
	if nb != nil && nb.PeerID != nil {
		_ = h.NB.DeletePeer(*nb.PeerID)
	}
	if nb != nil && nb.SetupKeyRef != nil {
		_ = h.NB.DeleteSetupKey(*nb.SetupKeyRef)
	}
	if _, err := h.DB.Exec(`DELETE FROM clients WHERE id=$1`, id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.logActivity(actorOf(r), "client.delete", &id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- activity ----

// Activity returns recent activity-log entries enriched with the affected
// client's name (so the UI can show "rotated key — <client>" not just the action).
func (h *Handler) Activity(w http.ResponseWriter, r *http.Request) {
	type activityRow struct {
		ID         string    `db:"id" json:"id"`
		Actor      string    `db:"actor" json:"actor"`
		ClientID   *string   `db:"client_id" json:"client_id,omitempty"`
		ClientName *string   `db:"client_name" json:"client_name,omitempty"`
		Action     string    `db:"action" json:"action"`
		CreatedAt  time.Time `db:"created_at" json:"created_at"`
	}
	var rows []activityRow
	if err := h.DB.Select(&rows, `
		SELECT a.id, a.actor, a.client_id, c.name AS client_name, a.action, a.created_at
		FROM activity_log a
		LEFT JOIN clients c ON c.id = a.client_id
		ORDER BY a.created_at DESC LIMIT 200`); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows == nil {
		rows = []activityRow{}
	}
	writeJSON(w, http.StatusOK, rows)
}

// ---- agent ----

type agentRegisterReq struct {
	Token string `json:"token"`
}

// AgentRegister validates a one-time setup token and onboards the agent.
func (h *Handler) AgentRegister(w http.ResponseWriter, r *http.Request) {
	var req agentRegisterReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Token == "" {
		writeErr(w, http.StatusBadRequest, "token required")
		return
	}
	var st models.SetupToken
	err := h.DB.Get(&st, `SELECT * FROM setup_tokens WHERE token_hash=$1`, hashToken(req.Token))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "invalid token")
		return
	}
	if time.Now().After(st.ExpiresAt) {
		writeErr(w, http.StatusGone, "token expired")
		return
	}
	now := time.Now()
	// M-1 (2026-06-15): atomic one-time burn. The UPDATE only succeeds if the
	// token is still unused (used_at IS NULL); RowsAffected==0 means a concurrent
	// request already consumed it (or it was used before). This closes the
	// check-then-set race where two parallel registers could both pass the
	// earlier `if st.UsedAt != nil` check and both get a long-lived agent token.
	res, burnErr := h.DB.Exec(`UPDATE setup_tokens SET used_at=$1 WHERE id=$2 AND used_at IS NULL`, now, st.ID)
	if burnErr != nil {
		log.Printf("AgentRegister: burn token: %v", burnErr)
		writeErr(w, http.StatusInternalServerError, "token error")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, http.StatusConflict, "token already used")
		return
	}
	if _, err := h.DB.Exec(`UPDATE clients SET status='online', last_seen=$1, updated_at=now() WHERE id=$2`, now, st.ClientID); err != nil {
		log.Printf("AgentRegister: set client online: %v", err)
	}

	var setupKey string
	_ = h.DB.Get(&setupKey, `SELECT COALESCE(setup_key_full,'') FROM netbird_links WHERE client_id=$1`, st.ClientID)

	// Backend-owned key model: hand the agent the public key to install. The
	// agent does NOT generate keys; the private key stays encrypted in the DB.
	var pubKey string
	_ = h.DB.Get(&pubKey, `SELECT COALESCE(public_key,'') FROM ssh_keys WHERE client_id=$1 AND active=true LIMIT 1`, st.ClientID)

	// C-3 (2026-06-15): agent token TTL reduced from 365d to 90d to bound the
	// blast radius of a token stolen off a branch endpoint. (Full revocation /
	// refresh is a larger follow-up tracked in CONSULTANT_REVIEW.)
	agentTok, _ := h.Auth.Issue(st.ClientID, "agent", 90*24*time.Hour)
	h.logActivity("agent", "agent.register", &st.ClientID, nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"agent_token":      agentTok,
		"netbird_setupkey": setupKey,
		"netbird_api_url":  h.Cfg.NetbirdAPIURL,
		"heartbeat_secs":   20,
		"install_pubkey":   pubKey,
	})
}

type heartbeatReq struct {
	PeerID     string `json:"peer_id"`
	RotatedOK  bool   `json:"rotated_ok"`  // agent confirms it installed the latest public key
	LoginUser  string `json:"login_user"`  // OS login account (for connection info)
	SSHApplied bool   `json:"ssh_applied"` // agent confirms it re-upped with --allow-server-ssh
}

// AgentHeartbeat updates last_seen + the agent's NetBird peer_id, and returns
// pending commands. In the backend-owned key model the server NEVER ingests
// keys from the agent; instead, when a rotation is pending it PUSHES the new
// public key (install_pubkey) for the agent to install. The agent confirms with
// rotated_ok=true, which flips rotated_at and stops the push.
func (h *Handler) AgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	clientID, _ := r.Context().Value(auth.CtxSubject).(string)
	var status string
	err := h.DB.Get(&status, `SELECT status FROM clients WHERE id=$1`, clientID)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unknown client")
		return
	}

	var req heartbeatReq
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if req.PeerID != "" {
		_, _ = h.DB.Exec(`UPDATE netbird_links SET peer_id=$1 WHERE client_id=$2`, req.PeerID, clientID)
		// Auto-enable NetBird built-in SSH for this peer ONCE (zero manual steps).
		// Guarded by the ssh_enabled flag so we call the NetBird API only the first
		// time we learn the peer IP, not on every heartbeat.
		var alreadyEnabled bool
		_ = h.DB.Get(&alreadyEnabled, `SELECT COALESCE(ssh_enabled,false) FROM netbird_links WHERE client_id=$1`, clientID)
		if !alreadyEnabled {
			if err := h.NB.EnableSSH(req.PeerID); err == nil {
				_, _ = h.DB.Exec(`UPDATE netbird_links SET ssh_enabled=true WHERE client_id=$1`, clientID)
				h.logActivity("system", "netbird.ssh_enabled", &clientID, nil)
			}
		}
	}
	if req.LoginUser != "" {
		_, _ = h.DB.Exec(`UPDATE clients SET login_user=$1 WHERE id=$2`, req.LoginUser, clientID)
	}
	if req.SSHApplied {
		_, _ = h.DB.Exec(`UPDATE netbird_links SET ssh_applied=true WHERE client_id=$1`, clientID)
	}
	if req.RotatedOK {
		res, _ := h.DB.Exec(`UPDATE ssh_keys SET rotated_at=now() WHERE client_id=$1 AND active=true AND rotated_at IS NULL`, clientID)
		if res != nil {
			if n, _ := res.RowsAffected(); n > 0 {
				h.logActivity("agent", "agent.rotated_applied", &clientID, nil)
				// H-3 (2026-06-15): the new key is now confirmed installed on the
				// machine, so the previous (inactive) rollback key(s) are safe to
				// purge. We only delete inactive keys — never the active one.
				if _, delErr := h.DB.Exec(`DELETE FROM ssh_keys WHERE client_id=$1 AND active=false`, clientID); delErr != nil {
					log.Printf("heartbeat: purge superseded keys for %s: %v", clientID, delErr)
				}
			}
		}
	}

	if status != "disabled" {
		_, _ = h.DB.Exec(`UPDATE clients SET last_seen=now(), status='online', updated_at=now() WHERE id=$1`, clientID)
	}

	// Pending rotation = active key the agent hasn't confirmed installing yet.
	// While pending, push the public key so the agent installs exactly it.
	var pendingRotate bool
	var installPub string
	_ = h.DB.Get(&pendingRotate,
		`SELECT EXISTS(SELECT 1 FROM ssh_keys WHERE client_id=$1 AND active=true AND rotated_at IS NULL)`,
		clientID)
	if pendingRotate {
		_ = h.DB.Get(&installPub, `SELECT COALESCE(public_key,'') FROM ssh_keys WHERE client_id=$1 AND active=true LIMIT 1`, clientID)
	}
	// apply_ssh: ask the agent to (re)enable NetBird's built-in SSH server once
	// the dashboard side (ssh_enabled) is on but the agent hasn't applied it yet.
	// NetBird needs `down && up --allow-server-ssh` AFTER ssh_enabled propagates
	// (bug #2816), so the first install's up() isn't enough on its own.
	var sshEnabled, sshApplied bool
	_ = h.DB.Get(&sshEnabled, `SELECT COALESCE(ssh_enabled,false) FROM netbird_links WHERE client_id=$1`, clientID)
	_ = h.DB.Get(&sshApplied, `SELECT COALESCE(ssh_applied,false) FROM netbird_links WHERE client_id=$1`, clientID)
	applySSH := sshEnabled && !sshApplied

	reply := map[string]any{
		"disabled":       status == "disabled",
		"rotate":         pendingRotate,
		"install_pubkey": installPub,
		"apply_ssh":      applySSH,
	}
	// Auto-update: advertise the current signed release (if configured). The
	// agent verifies the Ed25519 signature + Authenticode + sha256 before applying.
	if h.Upd != nil {
		for k, v := range h.Upd.Advertise() {
			reply[k] = v
		}
	}
	writeJSON(w, http.StatusOK, reply)
}

// ---- small utils ----

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func actorOf(r *http.Request) string {
	if v, ok := r.Context().Value(auth.CtxSubject).(string); ok && v != "" {
		return v
	}
	return "system"
}
