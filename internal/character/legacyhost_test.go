package character

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// legacyFile is a host file as Thicket shipped it before the homelab bot
// (testdata/legacy-juni, copied from the last release with Juni).
func legacyFile(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "legacy-juni", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeLegacy(t *testing.T, dir, rel string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, legacyFile(t, rel), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUneditedJuniBecomesPatch(t *testing.T) {
	r, dir := newReg(t)
	writeLegacy(t, dir, "juniper.md")
	writeLegacy(t, dir, "juniper/avatar.json")
	for _, f := range []string{"01-greeting", "02-something-broke", "03-new-sprig", "04-unfinished", "05-what-are-you"} {
		writeLegacy(t, dir, "juniper/voice_tests/"+f+".yaml")
	}
	if err := r.EnsureDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	h, ok := r.Host()
	if !ok || h.ID != "juniper" || h.Name != "Patch" || r.LegacyHostKept() {
		t.Fatalf("host not upgraded: %+v", h)
	}
	av, _ := os.ReadFile(filepath.Join(dir, "juniper", "avatar.json"))
	if !strings.Contains(string(av), "lantern") {
		t.Errorf("avatar not upgraded: %s", av)
	}
	tests, err := LoadVoiceTests(dir, "juniper")
	if err != nil || len(tests) != 5 || !strings.Contains(tests[0].Prompt, "patch") {
		t.Errorf("voice tests not upgraded: %v %+v", err, tests)
	}
	if hash, _ := r.hashes.CharacterFileHash(context.Background(), "juniper"); hash == "" {
		t.Error("the new file's hash wasn't stored")
	}
}

func TestEditedJuniIsKept(t *testing.T) {
	r, dir := newReg(t)
	b := legacyFile(t, "juniper.md")
	edited := strings.Replace(string(b), `quiet_hours: "22:00-08:00"`, `quiet_hours: "23:00-07:00"`, 1)
	if edited == string(b) {
		t.Fatal("edit didn't apply")
	}
	os.WriteFile(filepath.Join(dir, "juniper.md"), []byte(edited), 0o644)
	writeLegacy(t, dir, "juniper/voice_tests/03-new-sprig.yaml")
	os.WriteFile(filepath.Join(dir, "juniper", "voice_tests", "99-mine.yaml"), []byte("prompt: x\nreference: y\n"), 0o644)
	if err := r.EnsureDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Load()
	if h, _ := r.Host(); h == nil || h.Name != "Juniper" || !r.LegacyHostKept() {
		t.Fatalf("an edited Juni must be kept: %+v", h)
	}
	if _, err := os.Stat(filepath.Join(dir, "juniper", "voice_tests", "99-mine.yaml")); err != nil {
		t.Fatal("the person's own voice test was removed")
	}
}

func TestUpgradeKeepsEditedVoiceTests(t *testing.T) {
	r, dir := newReg(t)
	writeLegacy(t, dir, "juniper.md")
	writeLegacy(t, dir, "juniper/voice_tests/01-greeting.yaml")
	os.WriteFile(filepath.Join(dir, "juniper", "voice_tests", "99-mine.yaml"), []byte("prompt: x\nreference: y\n"), 0o644)
	if err := r.EnsureDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Load()
	if h, _ := r.Host(); h == nil || h.Name != "Patch" {
		t.Fatalf("host not upgraded: %+v", h)
	}
	if _, err := os.Stat(filepath.Join(dir, "juniper", "voice_tests", "99-mine.yaml")); err != nil {
		t.Fatal("a voice-test folder with the person's own tests must be left alone")
	}
}
