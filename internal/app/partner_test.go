package app

// "Add my partner's sprig": the owner asks Patch for an invite, the partner
// arrives from it and is greeted and helped to a sprig of their own, and
// that sprig is private: the owner's dashboard, API and trail show only
// that it exists, what it costs and whether it's working.

import (
	"strings"
	"testing"
	"time"

	"github.com/theshield2594/thicket/internal/channel"
	"github.com/theshield2594/thicket/internal/store"
)

func partnerDM(user, text string) channel.Incoming {
	return channel.Incoming{Channel: "discord", ChatID: "dm-" + user, MessageID: "m-" + text, UserID: user, Text: text, IsDM: true}
}

// chatRequest finds the newest model request whose messages mention s.
func chatRequest(fm *fakeModel, s string) (string, bool) {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	for i := len(fm.reqs) - 1; i >= 0; i-- {
		for _, m := range fm.reqs[i].Messages[1:] {
			if strings.Contains(m.Content, s) {
				return fm.reqs[i].Messages[0].Content, true
			}
		}
	}
	return "", false
}

// Someone already on Thicket gets nothing from a join code.
func TestJoinCodeForKnownAccount(t *testing.T) {
	a, fc, _, ctx := setup(t)
	onboard(t, a, fc, ctx)
	tok, _ := a.DB.CreateInvite(ctx, store.Invite{Role: store.RoleMember, Name: "X"}, time.Hour)
	a.Engine.HandleIncoming(ctx, dm("join-"+tok))
	if got := sentText(fc.take()); !strings.Contains(got, "already set up") {
		t.Fatalf("owner sending a join code: %q", got)
	}
	if inv, err := a.DB.InviteByToken(ctx, tok); err != nil || inv == nil {
		t.Fatal("the invite should still be usable")
	}
}
