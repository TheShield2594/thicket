package agent

import (
	"testing"
	"time"

	"github.com/theshield2594/thicket/internal/store"
)

func days(total float64, used ...float64) []store.LabSample {
	var out []store.LabSample
	for i, u := range used {
		out = append(out, store.LabSample{Kind: "disk", Used: u, Total: total, At: time.Unix(int64(i)*86400, 0)})
	}
	return out
}

func TestTrend(t *testing.T) {
	for name, c := range map[string]struct {
		in   []store.LabSample
		want int
	}{
		"steady growth":          {days(100, 50, 52, 54, 56, 58, 60), 20},
		"one odd day":            {days(100, 50, 52, 54, 55, 58, 60, 62), 19},
		"too early to say":       {days(100, 50, 60, 70), 0},
		"flat":                   {days(100, 80, 80, 80, 80, 80), 0},
		"shrinking":              {days(100, 80, 79, 78, 77, 76), 0},
		"cleaned up, then grows": {days(100, 80, 85, 90, 95, 40, 41, 42, 43, 44), 56},
		"bigger disk":            {append(days(50, 40, 42, 44, 46), days(500, 0, 0, 0, 0, 48)[4]), 0},
	} {
		got, _ := trend(c.in)
		if got.DaysToFull != c.want {
			t.Errorf("%s: %d days, want %d", name, got.DaysToFull, c.want)
		}
	}
}

func TestDescribeChange(t *testing.T) {
	item := func(kv ...string) store.LabItem {
		a := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			a[kv[i]] = kv[i+1]
		}
		return store.LabItem{Name: "web", Attrs: a}
	}
	for _, c := range []struct {
		old, now        store.LabItem
		summary, detail string
	}{
		{item("version", "1"), item("version", "1"), "", ""},
		{item("version", "1", "image id", "a"), item("version", "2", "image id", "b"), "web: version 1 → 2", ""},
		{item("image id", "a"), item("image id", "b"), "web: it runs a new build of its image", ""},
		{item("file", "a\nb\nc", "file hash", "1"), item("file", "a\nB\nc", "file hash", "2"), "web: its file changed", "- b\n+ B"},
		{item("file", "a", "file hash", "1"), item("file", "a", "file hash", "2"), "web: a hidden value in its file changed", ""},
		{item("layout", "port 80:80/tcp, network x"), item("layout", "port 81:80/tcp, network x"), "web: its ports, mounts or networks changed", "- port 80:80/tcp\n+ port 81:80/tcp"},
	} {
		if s, d := describeChange(c.old, c.now); s != c.summary || d != c.detail {
			t.Errorf("got %q %q, want %q %q", s, d, c.summary, c.detail)
		}
	}
}
