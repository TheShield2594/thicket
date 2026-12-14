package app

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/theshield2594/thicket/internal/agent"
	"github.com/theshield2594/thicket/internal/channel"
	"github.com/theshield2594/thicket/internal/character"
	"github.com/theshield2594/thicket/internal/store"
	"github.com/theshield2594/thicket/internal/web"
)

func kidSprig(kid, parent int64) string {
	return fmt.Sprintf(`---
id: bramble
name: Bramble
role: A friendly companion for Max.
household: kid
kids: [%d]
parents: [%d]
personality:
  traits: [playful]
voice:
  style: [short and kind]
tools: ["mcp:ha/get_state", "mcp:ha/turn_on"]
---
Bramble likes games.
`, kid, parent)
}

func from(user, chat, text string) channel.Incoming {
	return channel.Incoming{Channel: "discord", ChatID: chat, MessageID: fmt.Sprint(len(text)) + text[:min(4, len(text))], UserID: user, UserName: user, Text: text, IsDM: true}
}

func toolNames(fm *fakeModel) map[string]bool {
	out := map[string]bool{}
	for _, d := range lastChatReq(fm).Tools {
		out[d.Function.Name] = true
	}
	return out
}

type household struct {
	a        *App
	fc       *fakeChannel
	fm       *fakeModel
	ctx      context.Context
	owner    *store.User // parent of Bramble
	kim      *store.User // another adult
	kid      *store.User
	reads    func() int32
	writes   func() int32
	kidSays  func(text string) []sent
	kimSays  func(text string) []sent
	ownerSay func(text string) []sent
	day      time.Time // set by fixDay
}

func setupHousehold(t *testing.T) *household {
	t.Helper()
	a, fc, fm, ctx, reads, writes := ready(t)
	owner, _ := a.DB.UserByExternal(ctx, "discord", "owner")
	kim, err := a.DB.CreateUser(ctx, "discord", "kim", "Kim", store.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	kid, err := a.DB.CreateUser(ctx, "discord", "max", "Max", store.RoleKid)
	if err != nil {
		t.Fatal(err)
	}
	if !kid.IsKid() || kid.IsAdmin() || kim.IsKid() {
		t.Fatalf("roles: kid %+v kim %+v", kid, kim)
	}
	// Made through Thicket (as Patch or the API would), so it can be changed later.
	c, err := character.Parse([]byte(kidSprig(kid.ID, owner.ID)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Chars.Write(ctx, c); err != nil {
		t.Fatal(err)
	}
	fc.take()
	say := func(user, chat string) func(string) []sent {
		return func(text string) []sent {
			a.Engine.HandleIncoming(ctx, from(user, chat, text))
			return fc.take()
		}
	}
	return &household{a: a, fc: fc, fm: fm, ctx: ctx, owner: owner, kim: kim, kid: kid,
		reads: reads.Load, writes: writes.Load,
		kidSays: say("max", "dm-max"), kimSays: say("kim", "dm-kim"), ownerSay: say("owner", "dm-owner")}
}

func personas(out []sent) string {
	var p []string
	for _, s := range out {
		p = append(p, s.persona)
	}
	return strings.Join(p, ",")
}

func TestFamilyMemoryIsSeparate(t *testing.T) {
	h := setupHousehold(t)
	systemOf := func() string { return lastChatReq(h.fm).Messages[0].Content }

	h.ownerSay("Patch, remember my dog is called Biscuit") // private to the owner
	h.kimSays("Patch, remember we are vegetarian")         // family memory

	h.ownerSay("Patch, what's for dinner?")
	if s := systemOf(); !strings.Contains(s, "vegetarian") || !strings.Contains(s, "Biscuit") {
		t.Fatal("the owner should see family memory and their own")
	}
	h.kimSays("Patch, what's for dinner?")
	if s := systemOf(); !strings.Contains(s, "vegetarian") || strings.Contains(s, "Biscuit") {
		t.Fatal("Kim should see family memory but not the owner's private memory")
	}
	if mems, _ := h.a.DB.AllMemories(h.ctx, h.kim.ID); len(mems) != 0 {
		t.Fatalf("family memory leaked into Kim's private memories: %+v", mems)
	}
}

func TestTrailUndo(t *testing.T) {
	h := setupHousehold(t)
	a, ctx := h.a, h.ctx
	if err := a.Engine.SetToolLevel(ctx, h.kim, "hal", "mcp_ha__turn_on", store.LevelAct); err == nil {
		t.Fatal("a member changed a level")
	}
	if err := a.Engine.SetToolLevel(ctx, h.owner, "hal", "mcp_ha__turn_on", store.LevelAct); err != nil {
		t.Fatal(err)
	}
	if lv, _ := a.DB.ExactToolLevel(ctx, "hal", "mcp_ha__turn_on"); lv != store.LevelAct {
		t.Fatalf("level: %q", lv)
	}
	trail, _ := a.DB.Trail(ctx, h.owner.ID, 1)
	if len(trail) != 1 || trail[0].Kind != store.TrailLevel || !trail[0].Undoable {
		t.Fatalf("trail: %+v", trail)
	}
	for who, u := range map[string]*store.User{"member": h.kim, "kid": h.kid} {
		if _, err := a.Engine.UndoTrail(ctx, u, trail[0].ID); err == nil {
			t.Fatalf("a %s undid a permission change", who)
		}
	}
	if _, err := a.Engine.UndoTrail(ctx, h.owner, trail[0].ID); err != nil {
		t.Fatal(err)
	}
	if lv, _ := a.DB.ExactToolLevel(ctx, "hal", "mcp_ha__turn_on"); lv != "" {
		t.Fatalf("level after undo: %q", lv)
	}
	if _, err := a.Engine.UndoTrail(ctx, h.owner, trail[0].ID); !errors.Is(err, agent.ErrAlreadyUndone) {
		t.Fatalf("undone twice: %v", err)
	}
}

func TestDashboardChanges(t *testing.T) {
	h := setupHousehold(t)
	a, ctx := h.a, h.ctx
	if err := a.Engine.SetToolLevel(ctx, h.owner, "hal", "mcp_ha__turn_on", store.LevelAct); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Dashboard.Handler())
	defer srv.Close()
	session, _ := a.DB.CreateWebSession(ctx, h.owner.ID, "test", web.SessionTTL)
	_, body := getDashboard(t, srv, session)
	if !strings.Contains(body, `id="changes"`) || !strings.Contains(body, "mcp_ha__turn_on for hal: default → act") || !strings.Contains(body, `value="undo"`) {
		t.Fatalf("changes not shown with an undo button:\n%s", body)
	}
	trail, _ := a.DB.Trail(ctx, h.owner.ID, 1)
	if code, _ := postAct(t, srv, session, url.Values{"csrf": {csrfFrom(t, body)}, "kind": {"trail"}, "id": {itoa(trail[0].ID)}, "action": {"undo"}}); code != 303 {
		t.Fatalf("undo from the dashboard: %d", code)
	}
	if lv, _ := a.DB.ExactToolLevel(ctx, "hal", "mcp_ha__turn_on"); lv != "" {
		t.Fatalf("level after dashboard undo: %q", lv)
	}
	// Kids don't get the changes list.
	ks, _ := a.DB.CreateWebSession(ctx, h.kid.ID, "test", web.SessionTTL)
	if _, kbody := getDashboard(t, srv, ks); strings.Contains(kbody, `id="changes"`) {
		t.Fatal("a kid saw the changes list")
	}
}
