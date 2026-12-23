package agent

import (
	"strings"
	"testing"

	"github.com/theshield2594/thicket/internal/character"
	"github.com/theshield2594/thicket/internal/store"
)

func TestHomelabBotPrompt(t *testing.T) {
	owner := &store.User{ID: 1, Role: store.RoleOwner}
	sys := hostPrompt(owner, func(in *promptInput) { in.homelab, in.homelabUp = true, true })
	for _, want := range []string{
		"the homelab bot in this Thicket",
		"## Looking after the homelab", "docker_inspect", `tool "homelab_issues"`,
		"First-run onboarding (you are the homelab bot)", "Get to know the lab", "call homelab_overview",
		"## One bot", "lab_changes first", "docker_update_plan explains one",
	} {
		if !strings.Contains(sys, want) {
			t.Errorf("homelab bot prompt missing %q", want)
		}
	}
	for _, not := range []string{
		"a sprig in Thicket", "just for you, or for your household?", "## Adding people",
		"## Bringing on new sprigs", "## Starter sprigs", "The homelab integration isn't connected",
	} {
		if strings.Contains(sys, not) {
			t.Errorf("homelab bot prompt shouldn't have %q", not)
		}
	}

	// Not connected: say so, and how to set it up, never guess.
	down := hostPrompt(owner, func(in *promptInput) { in.homelab = true })
	if strings.Contains(down, "## History, updates and drills") {
		t.Error("guidance for tools it doesn't have now is paid for with every reply")
	}
	if !strings.Contains(down, "isn't connected right now") || !strings.Contains(down, "HOMELAB_DOCKER_HOSTS") || !strings.Contains(down, "never in chat") {
		t.Error("a disconnected plugin isn't explained")
	}

	// In a job (a trigger's run), the guide comes along; the tour doesn't.
	job := hostPrompt(owner, func(in *promptInput) { in.homelab, in.homelabUp, in.jobMode = true, true, true })
	if !strings.Contains(job, "## Looking after the homelab") || strings.Contains(job, "First-run onboarding") {
		t.Error("job prompt: guide yes, onboarding no")
	}

	// A sprig without the homelab tools gets the plain framing.
	plain := hostPrompt(owner, nil)
	if strings.Contains(plain, "Looking after the homelab") || !strings.Contains(plain, "the assistant in this Thicket") {
		t.Error("a sprig without the homelab tools got the homelab prompt")
	}
}

func TestHomelabState(t *testing.T) {
	e := &Engine{}
	if h, _ := e.homelabState(&character.Character{Tools: []string{"mcp:homelab/*"}}); !h {
		t.Error("mcp:homelab/* is the homelab bot")
	}
	if h, _ := e.homelabState(&character.Character{Tools: []string{"mcp:homelab/docker_logs"}}); !h {
		t.Error("one homelab tool is enough")
	}
	if h, _ := e.homelabState(&character.Character{Tools: []string{"mcp:homelabx/*", "web"}}); h {
		t.Error("another integration isn't the homelab")
	}
	if h, up := e.homelabState(&character.Character{Tools: []string{"mcp:homelab/*"}, Household: character.TierKid}); h || up {
		t.Error("a kid sprig is never the homelab bot")
	}
}
