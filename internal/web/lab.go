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
