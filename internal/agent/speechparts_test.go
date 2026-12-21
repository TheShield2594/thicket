package agent

import (
	"reflect"
	"strings"
	"testing"
)

func TestSpeechParts(t *testing.T) {
	long := strings.Repeat("This sentence is here to fill a part up. ", 15)
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"Just one sentence", []string{"Just one sentence"}},
		{"Sure. The disk on nas01 is 91% full. Want me to look?", []string{"Sure. The disk on nas01 is 91% full.", "Want me to look?"}},
		{"Your backups ran at three last night! All six finished.\nNothing failed.", []string{"Your backups ran at three last night!", "All six finished.\nNothing failed."}},
		{"“Done,” I said. Then I left.", []string{"“Done,” I said. Then I left."}},
	} {
		if got := speechParts(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("speechParts(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// Later parts are a few sentences at a time, and nothing is lost.
	text := "First things first, the router is fine. " + long
	parts := speechParts(strings.TrimSpace(text))
	if len(parts) < 3 || parts[0] != "First things first, the router is fine." {
		t.Fatalf("parts: %q", parts)
	}
	for _, p := range parts[1:] {
		if len(p) > partMax {
			t.Errorf("part too long (%d): %q", len(p), p)
		}
	}
	if strings.Join(strings.Fields(strings.Join(parts, " ")), " ") != strings.Join(strings.Fields(text), " ") {
		t.Fatal("words were lost or changed")
	}
}
