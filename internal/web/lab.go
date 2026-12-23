package web

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/theshield2594/thicket/internal/store"
)

// LabStatus is a read-only snapshot of the homelab for the web app's call
// screen: the homelab plugin's overview, as JSON. ok=false when the plugin
// isn't connected.
type LabStatus func(ctx context.Context) (json.RawMessage, bool, error)

// LabHistory is the lab's recent past: problems, changes and trends.
type LabHistory func(ctx context.Context) (any, error)

// labHistory serves GET /api/lab/history.
func (a *Adapter) labHistory(w http.ResponseWriter, r *http.Request, u *store.User) {
	// It has stack files and what the bot reported: admins only.
	if a.LabHistory == nil || !u.IsAdmin() {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	v, err := a.LabHistory(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// lab serves GET /api/lab: what the bot sees in the lab right now.
func (a *Adapter) lab(w http.ResponseWriter, r *http.Request, u *store.User) {
	if a.Lab == nil {
		writeJSON(w, http.StatusOK, map[string]any{"connected": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	v, ok, err := a.Lab(ctx)
	switch {
	case !ok:
		writeJSON(w, http.StatusOK, map[string]any{"connected": false})
	case err != nil:
		writeJSON(w, http.StatusOK, map[string]any{"connected": true, "error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"connected": true, "overview": v})
	}
}
