package setup

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestGeneratedDiVoidKeyMatchesOwnerFormat(t *testing.T) {
	s := prepared(t)
	key, e := s.secret("divoid-key")
	if e != nil || !regexp.MustCompile(`^[A-Z0-9]{12}\.[A-Z0-9]{24}$`).MatchString(key) {
		t.Fatal("generated key violates owner format")
	}
}

func TestProjectedStateRejectsEscapingSymlink(t *testing.T) {
	source := prepared(t)
	target := t.TempDir()
	if os.Symlink(filepath.Join(source.Dir, "manifest.json"), filepath.Join(target, "manifest.json")) != nil {
		t.Fatal("escaping fixture")
	}
	t.Setenv("PROCESSOR_SETUP_STATE_MODE", "projected")
	if _, e := (Store{Dir: target}).read("manifest.json"); e == nil {
		t.Fatal("escaped projection root")
	}
}
