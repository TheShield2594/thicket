package app

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theshield2594/thicket/internal/agent"
	"github.com/theshield2594/thicket/internal/channel"
	"github.com/theshield2594/thicket/internal/llm"
	"github.com/theshield2594/thicket/internal/store"
)

func init() {
	files["https://cdn.example/manual.pdf"] = struct {
		body []byte
		ct   string
	}{[]byte("%PDF-1.4\n" + strings.Repeat("<< /Type /Page >>\n", 40)), "application/pdf"}
}

func manualPDF(text string) channel.Incoming {
	in := dm(text)
	in.Attachments = []channel.Attachment{{Name: "manual.pdf", URL: "https://cdn.example/manual.pdf", ContentType: "application/pdf", Size: 800}}
	return in
}

// A PDF that would cost more than the threshold to OCR asks first, with
// the figure; "go ahead" reads it, and the estimate is checked against
// what it cost.
func TestCostlyPDFAsksFirst(t *testing.T) {
	a, fc, fm, ctx := setup(t)
	a.Engine.FetchAttachment = fakeFetch
	onboard(t, a, fc, ctx)
	for k, v := range map[string]string{"pdf_engine": "mistral-ocr", "budget.ask_above_usd": "0.10"} {
		if err := a.Settings.Set(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	// A short PDF is under the threshold: no question.
	a.Engine.HandleIncoming(ctx, pdfMessage("what's in this?"))
	if out := sentText(fc.take()); strings.Contains(out, "go ahead") {
		t.Fatalf("asked about a 2-page PDF:\n%s", out)
	}

	before := fm.calls
	a.Engine.HandleIncoming(ctx, manualPDF("summarise this manual"))
	out := sentText(fc.take())
	if fm.calls != before {
		t.Fatal("the model was called before the person agreed to the cost")
	}
	if !strings.Contains(out, "manual.pdf (40 pages) with OCR, about $0.08") || !strings.Contains(out, "will cost about $0.") || !strings.Contains(out, "go ahead") {
		t.Fatalf("want the estimate and a question:\n%s", out)
	}
	a.Engine.HandleIncoming(ctx, dm("go ahead"))
	fc.take()
	if req := lastChatReq(fm); !llmHasFile(req, "manual.pdf") {
		t.Fatal("the PDF wasn't sent after go ahead")
	}
	ests, _ := a.DB.Estimates(ctx, time.Now().Add(-time.Hour), 10)
	var got *store.Estimate
	for i := range ests {
		if ests[i].Kind == "pdf" && strings.Contains(ests[i].What, "manual.pdf") {
			got = &ests[i]
		}
	}
	if got == nil || got.Outcome != store.EstimateRan || !got.Finished || got.ActualUSD <= 0 {
		t.Fatalf("estimate vs actual not recorded: %+v", ests)
	}

	// "no" leaves it.
	a.Engine.HandleIncoming(ctx, manualPDF("and this one"))
	fc.take()
	before = fm.calls
	a.Engine.HandleIncoming(ctx, dm("no"))
	if out := sentText(fc.take()); !strings.Contains(out, "left it") || fm.calls != before {
		t.Fatalf("no: %s", out)
	}
}

// Over a cap, a costly action is refused, saying by how much.
func TestCostlyActionRefusedOverCap(t *testing.T) {
	a, fc, fm, ctx := setup(t)
	a.Engine.FetchAttachment = fakeFetch
	onboard(t, a, fc, ctx)
	owner, _ := a.DB.UserByExternal(ctx, "discord", "owner")
	if err := a.Settings.Set(ctx, "pdf_engine", "mistral-ocr"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Engine.SetSprigCap(ctx, owner, "juniper", "monthly", 0.05); err != nil {
		t.Fatal(err)
	}
	before := fm.calls
	a.Engine.HandleIncoming(ctx, manualPDF("summarise this manual"))
	out := sentText(fc.take())
	if fm.calls != before {
		t.Fatal("model called for a refused action")
	}
	if !strings.Contains(out, "I didn't start on that") || !strings.Contains(out, "more than Patch's monthly cap has left") {
		t.Fatalf("want a refusal with the figures:\n%s", out)
	}
}

func llmHasFile(req llm.Request, name string) bool {
	for _, m := range req.Messages {
		for _, f := range m.Files {
			if f.Name == name {
				return true
			}
		}
	}
	return false
}

// Review fixes: a cap can't be NaN or infinite, and undoing an older cap
// change doesn't overwrite a newer one.
func TestSprigCapEdgeCases(t *testing.T) {
	h := setupHousehold(t)
	a, ctx := h.a, h.ctx
	for _, bad := range []float64{math.NaN(), math.Inf(1)} {
		if _, err := a.Engine.SetSprigCap(ctx, h.owner, "bramble", "monthly", bad); err == nil {
			t.Fatalf("cap %v accepted", bad)
		}
	}
	a.Engine.SetSprigCap(ctx, h.owner, "bramble", "monthly", 2)
	a.Engine.SetSprigCap(ctx, h.owner, "bramble", "monthly", 0.5)
	trail, _ := a.DB.Trail(ctx, 0, 10)
	var first int64
	for _, e := range trail {
		if e.Kind == store.TrailCap && strings.Contains(e.Summary, "→ $2.00") {
			first = e.ID
		}
	}
	if _, err := a.Engine.UndoTrail(ctx, h.owner, first); err == nil || !strings.Contains(err.Error(), "changed again since") {
		t.Fatalf("undoing an older cap change: %v", err)
	}
	if v := a.Settings.Float(ctx, "budget.character.bramble.monthly_usd"); v != 0.5 {
		t.Fatalf("the newer cap was overwritten: %v", v)
	}
}

// Only the latest change to a cap can be undone, even when a newer change
// set the same figure again; undoing newest-first walks all the way back.
func TestSprigCapUndoIsLatestFirst(t *testing.T) {
	h := setupHousehold(t)
	a, ctx := h.a, h.ctx
	for _, v := range []float64{1, 2, 0.5, 2} {
		if _, err := a.Engine.SetSprigCap(ctx, h.owner, "bramble", "monthly", v); err != nil {
			t.Fatal(err)
		}
	}
	cur := func() float64 { return a.Settings.Float(ctx, "budget.character.bramble.monthly_usd") }
	trail, _ := a.DB.TrailOfKind(ctx, store.TrailCap, "bramble", 10) // newest first
	if len(trail) != 4 {
		t.Fatalf("cap changes: %d", len(trail))
	}
	// $1 → $2 (an older change; the cap is $2 again, but not from it).
	if _, err := a.Engine.UndoTrail(ctx, h.owner, trail[2].ID); !errors.Is(err, agent.ErrUndoStale) || cur() != 2 {
		t.Fatalf("undoing an older change: %v, cap %v", err, cur())
	}
	for i, want := range []float64{0.5, 2, 1, 0} {
		if _, err := a.Engine.UndoTrail(ctx, h.owner, trail[i].ID); err != nil || cur() != want {
			t.Fatalf("undo %d: %v, cap %v (want %v)", i, err, cur(), want)
		}
	}
}

// An approved tool call is checked against the estimate its approval was
// asked with (carried by the approval itself), not a fresh, possibly
// lower, figure.
func TestApprovalKeepsItsEstimate(t *testing.T) {
	a, fc, _, ctx := setup(t)
	onboard(t, a, fc, ctx)
	owner, _ := a.DB.UserByExternal(ctx, "discord", "owner")
	if err := a.Settings.Set(ctx, "budget.ask_above_usd", "0.01"); err != nil {
		t.Fatal(err)
	}
	a.Engine.HandleIncoming(ctx, dm("search the web for tomato care"))
	if out := sentText(fc.take()); !strings.Contains(out, "This will cost about $0.02") {
		t.Fatalf("want a cost question: %s", out)
	}
	pending, _ := a.DB.PendingApprovals(ctx, owner.ID, time.Hour)
	if len(pending) != 1 || pending[0].EstimateID == 0 {
		t.Fatalf("approval doesn't carry its estimate: %+v", pending)
	}
	// Make the figure that was asked about one that no longer fits the cap.
	a.DB.DB().Exec("UPDATE estimates SET estimate_usd = 5 WHERE id = ?", pending[0].EstimateID)
	if _, err := a.Engine.SetSprigCap(ctx, owner, "juniper", "monthly", 1); err != nil {
		t.Fatal(err)
	}
	a.Engine.HandleIncoming(ctx, dm("approve"))
	fc.take()
	runs, _ := a.DB.Estimates(ctx, time.Now().Add(-time.Hour), 10)
	found := false
	for _, r := range runs {
		if r.ID == pending[0].EstimateID {
			found = true
			if r.Outcome != store.EstimateRefused {
				t.Fatalf("approved call ran against a lower figure: %+v", r)
			}
		}
	}
	if !found {
		t.Fatal("the asked estimate is gone")
	}
}

// failInserts makes every insert into table fail until the returned func
// is called, like a full disk or a locked database would.
func failInserts(t *testing.T, a *App, table string) func() {
	t.Helper()
	if _, err := a.DB.DB().Exec(`CREATE TRIGGER fail_` + table + ` BEFORE INSERT ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := a.DB.DB().Exec(`DROP TRIGGER fail_` + table); err != nil {
			t.Fatal(err)
		}
	}
}

// A cap change that can't be recorded in the trail is put back and
// reported as failed: undo could never tell it was the newest change.
func TestSprigCapTrailWriteFailure(t *testing.T) {
	h := setupHousehold(t)
	a, ctx := h.a, h.ctx
	if _, err := a.Engine.SetSprigCap(ctx, h.owner, "bramble", "monthly", 2); err != nil {
		t.Fatal(err)
	}
	restore := failInserts(t, a, "trail")
	_, err := a.Engine.SetSprigCap(ctx, h.owner, "bramble", "monthly", 5)
	restore()
	if err == nil || !strings.Contains(err.Error(), "wasn't changed") {
		t.Fatalf("unrecorded cap change: %v", err)
	}
	if v := a.Settings.Float(ctx, "budget.character.bramble.monthly_usd"); v != 2 {
		t.Fatalf("the unrecorded cap stayed: %v", v)
	}
	// The recorded change is still the newest, so undoing it works.
	trail, _ := a.DB.TrailOfKind(ctx, store.TrailCap, "bramble", 1)
	if len(trail) != 1 || !strings.Contains(trail[0].Summary, "→ $2.00") {
		t.Fatalf("newest cap entry: %+v", trail)
	}
	if _, err := a.Engine.UndoTrail(ctx, h.owner, trail[0].ID); err != nil {
		t.Fatalf("undoing the recorded change: %v", err)
	}
}

const pipSearches = `---
id: pip
name: Pip
role: Looks things up.
personality:
  traits: [curious]
voice:
  style: [brisk]
tools: [web]
---
Pip looks things up.
`

// A paid web search inside a background task is covered by the task's own
// estimate: it isn't recorded again on its own, so the accuracy figures
// don't count it twice.
func TestSearchInsideATaskIsntEstimatedTwice(t *testing.T) {
	a, fc, fm, ctx := setup(t)
	onboard(t, a, fc, ctx)
	if err := os.WriteFile(filepath.Join(a.Cfg.CharactersDir, "pip.md"), []byte(pipSearches), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.Chars.Load(); err != nil {
		t.Fatal(err)
	}
	a.Engine.HandleIncoming(ctx, dm("have pip look into search the web for tomato care"))
	a.Engine.WaitTasks()
	fc.take()
	searched := false
	fm.mu.Lock()
	for _, r := range fm.reqs {
		searched = searched || r.WebResults > 0 && strings.Contains(r.Messages[1].Content, "tomato care")
	}
	fm.mu.Unlock()
	if !searched {
		t.Fatal("Pip's task never searched")
	}
	ests, _ := a.DB.Estimates(ctx, time.Now().Add(-time.Hour), 20)
	var tasks, searches int
	for _, e := range ests {
		switch e.Kind {
		case "task":
			tasks++
		case "search":
			searches++
		}
	}
	if tasks != 1 || searches != 0 {
		t.Fatalf("want the task's estimate only, got %d task and %d search: %+v", tasks, searches, ests)
	}
}
