package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/theshield2594/thicket/internal/api"
	"github.com/theshield2594/thicket/internal/auth"
	"github.com/theshield2594/thicket/internal/character"
	"github.com/theshield2594/thicket/internal/store"
)

// API version 2 is for apps (the iOS app first): the same chats as the web
// app, people and approvals, over bearer tokens. An
// app signs in with a username and password (or a one-time link) and gets
// a token of its own, which the person can revoke.
//
// Every rule is the engine's, not this file's: only admins change roles
// and levels, and every change goes in the trail.

// APIVersion is the version /api/v2 reports.
const APIVersion = "2.0"

// Household is what the API asks of the engine.
type Household interface {
	DecideApproval(ctx context.Context, u *store.User, id int64, approve bool) error
	UndoTrail(ctx context.Context, by *store.User, id int64) (string, error)
	SetToolLevel(ctx context.Context, by *store.User, sprig, tool, level string) error
	SetRole(ctx context.Context, by *store.User, userID int64, role string) error
	MailAllowlist(ctx context.Context, u *store.User, sprig string) ([]string, error)
	ChangeMailAllow(ctx context.Context, by *store.User, sprig string, add, remove []string, via string) ([]string, error)
}

// BrowserHousehold is what the API asks of the engine for sprigs'
// browser allowlists (docs/browser.md). The engine has it; a Household
// without it answers 404 there.
type BrowserHousehold interface {
	BrowserAllowlist(ctx context.Context, u *store.User, sprig string) ([]string, error)
	ChangeBrowserAllow(ctx context.Context, by *store.User, sprig string, add, remove []string, via string) ([]string, error)
}

const approvalMaxAge = 30 * time.Minute

// V2Handler serves /api/v2/.
func (a *Adapter) V2Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2", a.v2Info)
	mux.HandleFunc("GET /api/v2/", a.v2Info)
	mux.HandleFunc("POST /api/v2/auth/login", a.v2Login)
	mux.HandleFunc("POST /api/v2/auth/logout", a.bearer(a.v2Logout))
	mux.HandleFunc("GET /api/v2/me", a.bearer(a.v2Me))
	// Chats: the web app's threads ("<user id>.<sprig>").
	mux.HandleFunc("GET /api/v2/chats/{chat}/messages", a.bearer(a.messages))
	mux.HandleFunc("POST /api/v2/chats/{chat}/messages", a.bearer(a.post))
	mux.HandleFunc("DELETE /api/v2/chats/{chat}/messages/{id}", a.bearer(a.deleteMessage))
	mux.HandleFunc("POST /api/v2/chats/{chat}/messages/{id}/pin", a.bearer(a.pinMessage))
	mux.HandleFunc("GET /api/v2/chats/{chat}/messages/{id}/audio", a.bearer(a.audio))
	mux.HandleFunc("PUT /api/v2/sprigs/{id}/voice", a.bearer(a.setVoice))
	mux.HandleFunc("GET /api/v2/events", a.bearer(a.events))
	// The signed-in person's weekly digest choice.
	mux.HandleFunc("GET /api/v2/digest", a.bearer(a.getDigest))
	mux.HandleFunc("PUT /api/v2/digest", a.bearer(a.setDigest))
	// Approvals and the trail.
	mux.HandleFunc("GET /api/v2/approvals", a.bearer(a.v2Approvals))
	mux.HandleFunc("POST /api/v2/approvals/{id}", a.bearer(a.v2Decide))
	mux.HandleFunc("GET /api/v2/trail", a.bearer(a.v2Trail))
	mux.HandleFunc("POST /api/v2/trail/{id}/undo", a.bearer(a.v2Undo))
	mux.HandleFunc("PUT /api/v2/levels", a.bearer(a.v2SetLevel))
	mux.HandleFunc("GET /api/v2/sprigs/{id}/mail/allowlist", a.bearer(a.v2MailAllow))
	mux.HandleFunc("PATCH /api/v2/sprigs/{id}/mail/allowlist", a.bearer(a.v2ChangeMailAllow))
	mux.HandleFunc("GET /api/v2/sprigs/{id}/browser/allowlist", a.bearer(a.v2BrowserAllow))
	mux.HandleFunc("PATCH /api/v2/sprigs/{id}/browser/allowlist", a.bearer(a.v2ChangeBrowserAllow))
	// Household.
	mux.HandleFunc("GET /api/v2/household", a.bearer(a.v2Household))
	mux.HandleFunc("POST /api/v2/household/invites", a.bearer(a.v2Invite))
	mux.HandleFunc("PATCH /api/v2/household/members/{id}", a.bearer(a.v2SetRole))
	// Memory: facts and relationship memory.
	a.memoryRoutes(mux, "/api/v2", a.bearer)
	return mux
}

// bearer resolves an app token. No CSRF header is needed: browsers don't
// attach bearer tokens by themselves.
func (a *Adapter) bearer(next authed) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !strings.HasPrefix(tok, api.TokenPrefix) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeErr(w, http.StatusUnauthorized, "send Authorization: Bearer <token from POST /api/v2/auth/login>")
			return
		}
		t, err := a.DB.APITokenByHash(r.Context(), api.HashToken(strings.TrimSpace(tok)))
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unknown or revoked token")
			return
		}
		// An agent's token (thicket mcp) only reaches what /api/v1 lets
		// it: here it could answer approvals or run the household.
		if t.Kind == store.TokenMCP {
			writeErr(w, http.StatusForbidden, "this is an agent (mcp) token: it works only with thicket mcp and /api/v1")
			return
		}
		u, err := a.DB.UserByID(r.Context(), t.UserID)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "the token's user no longer exists")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), tokenKey{}, t)), u)
	}
}

type tokenKey struct{}

func (a *Adapter) v2Info(w http.ResponseWriter, r *http.Request) {
	if p := r.URL.Path; p != "/api/v2" && p != "/api/v2/" {
		writeErr(w, http.StatusNotFound, "no such endpoint")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": "thicket", "api": APIVersion,
		"auth": []string{"password", "link"}, "oidc": a.OIDC != nil})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "body must be JSON")
		return false
	}
	return true
}

// v2Login trades a username and password, or a one-time link token, for
// an app token. Lockouts are the web app's.
func (a *Adapter) v2Login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Link     string `json:"link"` // a one-time sign-in link, or just its token
		Device   string `json:"device"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	ctx, now := r.Context(), time.Now()
	device := strings.TrimSpace(body.Device)
	if device == "" {
		device = "app"
	}
	var uid int64
	verified := "" // the password hash a password sign-in checked against
	switch {
	case body.Link != "":
		token := body.Link
		if i := strings.LastIndex(token, "#"); i >= 0 {
			token = token[i+1:]
		}
		if !a.loginBegin(r, now) {
			writeErr(w, http.StatusTooManyRequests, "Too many sign-in attempts. Wait a minute and try again.")
			return
		}
		id, err := a.DB.RedeemWebLink(ctx, token)
		a.loginEnd(r, errors.Is(err, store.ErrNotFound))
		if err != nil || id == 0 { // a first-run owner link sets up in the browser, not an app
			writeErr(w, http.StatusUnauthorized, "That link has expired or was already used. Ask for a new one.")
			return
		}
		uid = id
	default:
		username := strings.TrimSpace(body.Username)
		if a.users.locked(a.clientIP(r), username, now) {
			writeErr(w, http.StatusTooManyRequests, "Too many wrong passwords for that username. Wait 15 minutes and try again.")
			return
		}
		if !a.loginBegin(r, now) {
			writeErr(w, http.StatusTooManyRequests, "Too many sign-in attempts. Wait a minute and try again.")
			return
		}
		u, hash, err := a.DB.LoginByUsername(ctx, username)
		verr := auth.VerifyPassword(hash, body.Password)
		ok := err == nil && verr == nil && hash != ""
		a.loginEnd(r, !ok)
		a.users.record(a.clientIP(r), username, ok, now)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "Wrong username or password.")
			return
		}
		uid, verified = u.ID, hash
	}
	token, hash, err := api.NewToken()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "couldn't make a token")
		return
	}
	id, err := a.DB.CreateTokenOfKind(ctx, uid, store.AppTokenPrefix+truncateName(device), store.TokenApp, hash)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	// A password change that finished while this sign-in was checked
	// ended the apps' tokens before this one existed. If the password is no
	// longer the one checked, this token goes too. (A change after this
	// check deletes it itself.)
	if verified != "" {
		if _, now, err := a.DB.LoginByUsername(ctx, strings.TrimSpace(body.Username)); err != nil || now != verified {
			_ = a.DB.RevokeAPIToken(ctx, id)
			writeErr(w, http.StatusUnauthorized, "The password changed while signing in. Sign in again.")
			return
		}
	}
	u, _ := a.DB.UserByID(ctx, uid)
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "token_id": id, "user": userView(u)})
}

func truncateName(s string) string {
	if len(s) > 40 {
		return s[:40]
	}
	return s
}

func (a *Adapter) v2Logout(w http.ResponseWriter, r *http.Request, _ *store.User) {
	t, _ := r.Context().Value(tokenKey{}).(*store.APIToken)
	if t != nil {
		_ = a.DB.RevokeAPIToken(r.Context(), t.ID)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func userView(u *store.User) map[string]any {
	if u == nil {
		return nil
	}
	return map[string]any{"id": u.ID, "name": u.Name, "role": u.Role, "admin": u.IsAdmin(), "kid": u.IsKid(), "timezone": u.Timezone}
}

func (a *Adapter) v2Me(w http.ResponseWriter, r *http.Request, u *store.User) {
	writeJSON(w, http.StatusOK, map[string]any{
		"user": userView(u), "sprigs": a.sprigViews(r.Context(), u),
		"chats": map[string]string{"sprig": strconv.FormatInt(u.ID, 10) + ".<sprig id>"},
	})
}

// --- approvals, trail, levels ---

func (a *Adapter) v2Approvals(w http.ResponseWriter, r *http.Request, u *store.User) {
	aps, err := a.DB.PendingApprovals(r.Context(), u.ID, approvalMaxAge)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	out := []map[string]any{}
	for _, ap := range aps {
		out = append(out, map[string]any{"id": ap.ID, "sprig": ap.Character, "tool": ap.Tool, "args": json.RawMessage(validJSON(ap.Args)), "created_at": ap.CreatedAt, "always_asks": ap.Floor})
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": out})
}

func validJSON(s string) string {
	if json.Valid([]byte(s)) {
		return s
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func (a *Adapter) v2Decide(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var b struct {
		Approve *bool `json:"approve"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	if b.Approve == nil {
		writeErr(w, http.StatusBadRequest, `send {"approve": true} or {"approve": false}`)
		return
	}
	if err := a.Household.DecideApproval(r.Context(), u, id, *b.Approve); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// v2Trail: admins see everything; others see what concerns them.
func (a *Adapter) v2Trail(w http.ResponseWriter, r *http.Request, u *store.User) {
	if u.IsKid() {
		writeErr(w, http.StatusForbidden, "the trail is for grown-ups")
		return
	}
	who := u.ID
	if u.IsAdmin() {
		who = 0
	}
	entries, err := a.DB.Trail(r.Context(), who, 200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	out := []store.TrailEntry{}
	for _, e := range entries {
		if a.Chars.PrivateFrom(e.Character, u.ID) {
			continue // someone else's private sprig
		}
		out = append(out, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"trail": out})
}

func (a *Adapter) v2Undo(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	msg, err := a.Household.UndoTrail(r.Context(), u, id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": msg})
}

func (a *Adapter) v2SetLevel(w http.ResponseWriter, r *http.Request, u *store.User) {
	var b struct {
		Sprig string `json:"sprig"`
		Tool  string `json:"tool"`
		Level string `json:"level"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	if err := a.Household.SetToolLevel(r.Context(), u, b.Sprig, b.Tool, b.Level); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- a sprig's mail allowlist (docs/mail.md) ---

func (a *Adapter) v2MailAllow(w http.ResponseWriter, r *http.Request, u *store.User) {
	list, err := a.Household.MailAllowlist(r.Context(), u, r.PathValue("id"))
	if errors.Is(err, store.ErrStorage) {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	if err != nil {
		// No such sprig, or not one they may see: the same answer.
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"allowlist": list})
}

func (a *Adapter) v2ChangeMailAllow(w http.ResponseWriter, r *http.Request, u *store.User) {
	var b struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	list, err := a.Household.ChangeMailAllow(r.Context(), u, r.PathValue("id"), b.Add, b.Remove, "through the API")
	if errors.Is(err, store.ErrStorage) {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"allowlist": list})
}

// --- a sprig's browser allowlist (docs/browser.md) ---

func (a *Adapter) browserHousehold(w http.ResponseWriter) (BrowserHousehold, bool) {
	h, ok := a.Household.(BrowserHousehold)
	if !ok {
		writeErr(w, http.StatusNotFound, "not found")
	}
	return h, ok
}

func (a *Adapter) v2BrowserAllow(w http.ResponseWriter, r *http.Request, u *store.User) {
	h, ok := a.browserHousehold(w)
	if !ok {
		return
	}
	list, err := h.BrowserAllowlist(r.Context(), u, r.PathValue("id"))
	if errors.Is(err, store.ErrStorage) {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	if err != nil {
		// No such sprig, or not one they may see: the same answer.
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"allowlist": list})
}

func (a *Adapter) v2ChangeBrowserAllow(w http.ResponseWriter, r *http.Request, u *store.User) {
	h, ok := a.browserHousehold(w)
	if !ok {
		return
	}
	var b struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	list, err := h.ChangeBrowserAllow(r.Context(), u, r.PathValue("id"), b.Add, b.Remove, "through the API")
	if errors.Is(err, store.ErrStorage) {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"allowlist": list})
}

// --- household ---

func (a *Adapter) v2Household(w http.ResponseWriter, r *http.Request, u *store.User) {
	if u.IsKid() {
		writeErr(w, http.StatusForbidden, "the household list is for grown-ups")
		return
	}
	users, err := a.DB.ListUsers(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	members := []map[string]any{}
	for i := range users {
		members = append(members, userView(&users[i]))
	}
	var sprigs []map[string]any
	for _, c := range a.Chars.All() {
		if c.PrivateFrom(u.ID) {
			// Someone's solo sprig is theirs alone: admins are told only
			// that it exists, and whose it is.
			if u.IsAdmin() {
				sprigs = append(sprigs, map[string]any{"tier": character.TierSolo, "private": true, "belongs_to": c.BelongsTo})
			}
			continue
		}
		v := map[string]any{"id": c.ID, "name": c.DisplayName(), "tier": c.Tier(), "avatar": a.avatarURL(c)}
		if c.IsKid() {
			v["kids"], v["parents"] = c.Kids, c.Parents
		}
		sprigs = append(sprigs, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members, "sprigs": sprigs})
}

func (a *Adapter) v2Invite(w http.ResponseWriter, r *http.Request, u *store.User) {
	if !u.IsAdmin() {
		writeErr(w, http.StatusForbidden, "only the owner or an admin can invite people")
		return
	}
	var b struct {
		Name string `json:"name"`
		Role string `json:"role"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	if b.Role != store.RoleAdmin && b.Role != store.RoleMember {
		writeErr(w, http.StatusBadRequest, "role must be admin or member")
		return
	}
	token, err := a.DB.CreateInvite(r.Context(), store.Invite{Role: b.Role, Name: strings.TrimSpace(b.Name), CreatedBy: u.ID}, 7*24*time.Hour)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"invite_url": strings.TrimRight(a.BaseURL, "/") + "/invite#" + token, "role": b.Role, "expires_in_days": 7})
}

func (a *Adapter) v2SetRole(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var b struct {
		Role string `json:"role"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	if err := a.Household.SetRole(r.Context(), u, id, b.Role); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
