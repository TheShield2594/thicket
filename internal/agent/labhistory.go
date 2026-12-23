package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/theshield2594/thicket/internal/store"
)

// What the lab's history is good for: describing a change, seeing where a
// disk is heading, and answering "since when?" and "what changed?".

// describeChange puts a change of something's setup in words.
func describeChange(old, now store.LabItem) (summary, detail string) {
	var parts, lines []string
	keys := map[string]bool{}
	for k := range old.Attrs {
		keys[k] = true
	}
	for k := range now.Attrs {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		if old.Attrs[k] != now.Attrs[k] {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		was, is := old.Attrs[k], now.Attrs[k]
		switch {
		case k == "file hash":
			if slices.Contains(names, "file") {
				continue
			}
			parts = append(parts, "a hidden value in its file changed")
		case k == "file":
			parts = append(parts, "its file changed")
			lines = append(lines, diffLines(was, is)...)
		case k == "layout":
			parts = append(parts, "its ports, mounts or networks changed")
			gone, added := diffSets(strings.Split(was, ", "), strings.Split(is, ", "))
			for _, g := range gone {
				lines = append(lines, "- "+g)
			}
			for _, a := range added {
				lines = append(lines, "+ "+a)
			}
		case k == "image id":
			if !slices.Contains(names, "version") && !slices.Contains(names, "image") {
				parts = append(parts, "it runs a new build of its image")
			}
		case k == "compose settings":
			if len(names) == 1 {
				parts = append(parts, "its compose settings changed")
			}
		case was == "":
			parts = append(parts, fmt.Sprintf("%s set to %s", k, truncate(is, 120)))
		case is == "":
			parts = append(parts, fmt.Sprintf("%s removed (was %s)", k, truncate(was, 120)))
		default:
			parts = append(parts, fmt.Sprintf("%s %s → %s", k, truncate(was, 120), truncate(is, 120)))
		}
	}
	if len(parts) == 0 {
		return "", ""
	}
	return now.Name + ": " + strings.Join(parts, "; "), strings.Join(lines, "\n")
}

func diffSets(a, b []string) (gone, added []string) {
	for _, x := range a {
		if x != "" && !slices.Contains(b, x) {
			gone = append(gone, x)
		}
	}
	for _, x := range b {
		if x != "" && !slices.Contains(a, x) {
			added = append(added, x)
		}
	}
	return gone, added
}

// diffLines lists the lines that went and came, up to 40 of them. It
// drops the common start and end and shows what's between: enough for an
// edit to a compose file.
func diffLines(a, b string) []string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		x, y = x[1:], y[1:]
	}
	for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
		x, y = x[:len(x)-1], y[:len(y)-1]
	}
	gone, added := diffSets(x, y)
	var out []string
	for _, l := range gone {
		out = append(out, "- "+l)
	}
	for _, l := range added {
		out = append(out, "+ "+l)
	}
	if len(out) > 40 {
		out = append(out[:40], fmt.Sprintf("(%d more lines)", len(out)-40))
	}
	return out
}

// LabTrend is where one number is heading.
type LabTrend struct {
	Metric      string  `json:"metric"`
	Label       string  `json:"label"`
	Kind        string  `json:"kind"`
	UsedPercent int     `json:"used_percent,omitempty"`
	Used        string  `json:"used"`
	PerDay      string  `json:"per_day,omitempty"`
	DaysToFull  int     `json:"days_to_full,omitempty"` // 0 = not filling up, or too early to say
	OverDays    int     `json:"over_days"`
	perDay      float64 // bytes
}

// trend fits a line through daily samples (Theil-Sen: the median of the
// slopes between every two days, so one odd day doesn't bend it). A big
// drop is a cleanup or a bigger disk: only what came after it counts.
func trend(days []store.LabSample) (LabTrend, bool) {
	if len(days) == 0 {
		return LabTrend{}, false
	}
	last := days[len(days)-1]
	t := LabTrend{Metric: last.Metric, Label: last.Label, Kind: last.Kind, Used: sizeText(last.Used)}
	if last.Total > 0 {
		t.UsedPercent = int(math.Round(last.Used / last.Total * 100))
	}
	from := 0
	for i := 1; i < len(days); i++ {
		if days[i-1].Used-days[i].Used > 0.05*max(days[i].Total, days[i-1].Used) || days[i].Total != days[i-1].Total {
			from = i
		}
	}
	days = days[from:]
	span := last.At.Sub(days[0].At).Hours() / 24
	t.OverDays = int(math.Round(span))
	if span < 2.9 || len(days) < 4 {
		return t, false
	}
	var slopes []float64
	for i := range days {
		for j := i + 1; j < len(days); j++ {
			slopes = append(slopes, (days[j].Used-days[i].Used)/(days[j].At.Sub(days[i].At).Hours()/24))
		}
	}
	sort.Float64s(slopes)
	t.perDay = slopes[len(slopes)/2]
	sign := "+"
	if t.perDay < 0 {
		sign = "-"
	}
	t.PerDay = sign + sizeText(math.Abs(t.perDay))
	if left := (last.Total - last.Used) / t.perDay; last.Total > 0 && t.perDay > 0 && left < 3650 {
		t.DaysToFull = max(1, int(math.Round(left)))
	}
	return t, true
}

func sizeText(b float64) string {
	for _, u := range []struct {
		n    float64
		name string
	}{{1 << 40, "TB"}, {1 << 30, "GB"}, {1 << 20, "MB"}} {
		if b >= u.n {
			return fmt.Sprintf("%.1f %s", b/u.n, u.name)
		}
	}
	return fmt.Sprintf("%.0f KB", b/1024)
}

// LabTrends lists where disks and memory are heading, the soonest to be
// full first.
func (e *Engine) LabTrends(ctx context.Context) ([]LabTrend, error) {
	daily, err := e.DB.LabDaily(ctx, e.now().Add(-labTrendWindow))
	if err != nil {
		return nil, err
	}
	out := []LabTrend{}
	for _, days := range daily {
		if e.now().Sub(days[len(days)-1].At) > 48*time.Hour {
			continue // it's gone
		}
		t, _ := trend(days)
		if t.Kind == "memory" {
			t.DaysToFull = 0 // memory doesn't fill the way a disk does
		}
		out = append(out, t)
	}
	soon := func(t LabTrend) int {
		if t.DaysToFull == 0 {
			return math.MaxInt
		}
		return t.DaysToFull
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case soon(a) != soon(b):
			return soon(a) < soon(b)
		case a.Kind != b.Kind:
			return a.Kind < b.Kind
		case a.UsedPercent != b.UsedPercent:
			return a.UsedPercent > b.UsedPercent
		}
		return a.Metric < b.Metric
	})
	return out, nil
}

// labForecast warns, at most weekly for each, about disks that will be
// full soon.
func (e *Engine) labForecast(ctx context.Context, to []labPerson) {
	if len(to) == 0 {
		return
	}
	ts, err := e.LabTrends(ctx)
	if err != nil {
		e.Log.Error("homelab trends", "err", err)
		return
	}
	var lines []string
	for _, t := range ts {
		if t.DaysToFull == 0 || t.DaysToFull > labFullSoon {
			continue
		}
		if ok, _ := e.DB.ClaimNotice(ctx, "labfull:"+t.Metric, 7*24*time.Hour); !ok {
			continue
		}
		lines = append(lines, fmt.Sprintf("📈 %s is %d%% full and grows about %s a day: at that rate it's full in about %d days.", upperFirst(t.Label), t.UsedPercent, strings.TrimPrefix(t.PerDay, "+"), t.DaysToFull))
	}
	if len(lines) == 0 {
		return
	}
	for _, p := range to {
		e.labNotice(ctx, p, strings.Join(lines, "\n")+"\nAsk me what's using the space if you'd like me to dig in.", "a disk that's filling up")
	}
}

// labTools let the homelab bot ask its own history.
func (e *Engine) labTools() []*Tool {
	return []*Tool{
		{
			Name:        "lab_history",
			Description: "Past and open problems in the homelab: when each started and ended, how often it came back, what you did and reported. Use it to tell a one-off from a pattern, and for 'what happened last night?'.",
			Params:      `{"type":"object","properties":{"about":{"type":"string","description":"only incidents that mention this, e.g. a container or pool name"},"days":{"type":"integer","description":"how far back (default 7, max 400)"}}}`,
			Lab:         true, Untrusted: true,
			Run: func(ctx context.Context, t *turn, args json.RawMessage) (string, error) {
				a, err := decode[struct {
					About string `json:"about"`
					Days  int    `json:"days"`
				}](args)
				if err != nil {
					return "", err
				}
				is, err := e.DB.LabIncidents(ctx, a.About, e.daysAgo(a.Days, 7), 40)
				if err != nil {
					return "", err
				}
				for n := range is {
					if !t.user.IsAdmin() { // notes hold what was said to someone else
						is[n].Notes = nil
					}
					for k := range is[n].Notes {
						is[n].Notes[k].Text = truncate(is[n].Notes[k].Text, 400)
					}
				}
				return labAnswer(is, len(is), "No problems recorded in that time.")
			},
		},
		{
			Name:        "lab_changes",
			Description: "What changed in the homelab and when: containers added, removed or updated (versions, ports, mounts), Portainer stack files, guest settings, versions of Proxmox, TrueNAS and Docker, finished updates and restore drills. Look here first when something broke that used to work.",
			Params:      `{"type":"object","properties":{"about":{"type":"string","description":"only changes that mention this"},"days":{"type":"integer","description":"how far back (default 3, max 400)"}}}`,
			Lab:         true, Untrusted: true,
			Run: func(ctx context.Context, _ *turn, args json.RawMessage) (string, error) {
				a, err := decode[struct {
					About string `json:"about"`
					Days  int    `json:"days"`
				}](args)
				if err != nil {
					return "", err
				}
				cs, err := e.DB.LabChanges(ctx, a.About, e.daysAgo(a.Days, 3), 60)
				if err != nil {
					return "", err
				}
				return labAnswer(cs, len(cs), "No changes recorded in that time.")
			},
		},
		{
			Name:        "lab_trends",
			Description: "Where disks and memory in the homelab are heading: how full, growth a day, and days until full. Needs a few days of history.",
			Params:      `{"type":"object","properties":{"about":{"type":"string","description":"only those whose name has this"}}}`,
			Lab:         true, Untrusted: true,
			Run: func(ctx context.Context, _ *turn, args json.RawMessage) (string, error) {
				a, err := decode[struct {
					About string `json:"about"`
				}](args)
				if err != nil {
					return "", err
				}
				ts, err := e.LabTrends(ctx)
				if err != nil {
					return "", err
				}
				want := strings.ToLower(strings.TrimSpace(a.About))
				ts = slices.DeleteFunc(ts, func(t LabTrend) bool { return !strings.Contains(strings.ToLower(t.Label+" "+t.Metric), want) })
				return labAnswer(ts[:min(len(ts), 60)], len(ts), "No numbers recorded yet.")
			},
		},
	}
}

func (e *Engine) daysAgo(days, def int) time.Time {
	if days <= 0 {
		days = def
	}
	return e.now().Add(-time.Duration(min(days, 400)) * 24 * time.Hour)
}

func labAnswer(v any, n int, none string) (string, error) {
	if n == 0 {
		return none, nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

// LabHistory is the lab's recent past for the web app.
type LabHistory struct {
	Incidents []store.LabIncident `json:"incidents"`
	Changes   []store.LabChange   `json:"changes"`
	Trends    []LabTrend          `json:"trends"`
}

// LabHistory reads the last week.
func (e *Engine) LabHistory(ctx context.Context) (*LabHistory, error) {
	var h LabHistory
	var err error
	since := e.now().Add(-7 * 24 * time.Hour)
	if h.Incidents, err = e.DB.LabIncidents(ctx, "", since, 30); err != nil {
		return nil, err
	}
	if h.Changes, err = e.DB.LabChanges(ctx, "", since, 30); err != nil {
		return nil, err
	}
	ts, err := e.LabTrends(ctx)
	if err != nil {
		return nil, err
	}
	h.Trends = slices.DeleteFunc(ts, func(t LabTrend) bool { return t.Kind != "disk" })
	h.Trends = h.Trends[:min(len(h.Trends), 12)]
	return &h, nil
}
