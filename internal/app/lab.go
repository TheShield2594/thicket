package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// labStatus asks the homelab plugin for its overview, for the web app's
// call screen. It only reads: CallReadOnly refuses a tool that changes
// anything.
func (a *App) labStatus(ctx context.Context) (json.RawMessage, bool, error) {
	if a.MCP == nil || !strings.HasPrefix(a.MCP.Status()["homelab"], "connected") {
		return nil, false, nil
	}
	res, err := a.MCP.CallReadOnly(ctx, "homelab", "homelab_overview", json.RawMessage(`{}`))
	if err != nil {
		return nil, true, err
	}
	if res.IsError {
		return nil, true, errors.New(res.Text)
	}
	if !json.Valid([]byte(res.Text)) {
		// Nothing set up yet: the plugin answers in words.
		b, _ := json.Marshal(map[string]string{"note": res.Text})
		return b, true, nil
	}
	return json.RawMessage(res.Text), true, nil
}
