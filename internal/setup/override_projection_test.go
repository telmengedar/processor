package setup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func committedOverrideFixture(t *testing.T) (Store, State, *httptest.Server) {
	t.Helper()
	s := prepared(t)
	state, e := s.load()
	if e != nil {
		t.Fatal("fixture load")
	}
	state.Principal = 7
	state.Root = 42
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/users/me" {
			json.NewEncoder(w).Encode(map[string]any{"id": 7, "enabled": true, "permissions": []string{"read", "write"}})
			return
		}
		id := int64(42)
		name, kind := rootName(state), rootType
		if r.URL.Query().Get("id") == "99" {
			id = 99
			name = "Explicit replacement"
			kind = "knowledge"
		}
		json.NewEncoder(w).Encode(map[string]any{"result": []Node{{ID: id, Name: name, Type: kind, Owner: 7}}})
	}))
	t.Cleanup(fake.Close)
	state.GraphURL = fake.URL
	if s.save(state) != nil {
		t.Fatal("fixture commit")
	}
	t.Setenv("PROCESSOR_DIVOID_URL", fake.URL)
	return s, state, fake
}
func TestRuntimeValidRootOverrideLeavesCommittedDefault(t *testing.T) {
	s, _, fake := committedOverrideFixture(t)
	g := HTTPGraph{Origin: fake.URL, Key: "synthetic"}
	replacement, e := g.Read(context.Background(), 99)
	if e != nil || replacement.ID != 99 || replacement.Owner != 7 {
		t.Fatal("replacement fixture not reached")
	}
	before, _ := s.read("manifest.json")
	t.Setenv("PROCESSOR_WORKFLOW_ROOT", "99")
	selected, env, e := s.runtime(context.Background())
	if e != nil || selected.Root != 99 || env["PROCESSOR_WORKFLOW_ROOT"] != "99" {
		t.Fatal("valid root override refused")
	}
	after, _ := s.read("manifest.json")
	if string(before) != string(after) {
		t.Fatal("runtime override changed generated default")
	}
}
func TestReconcileValidRootOverrideLeavesCommittedDefault(t *testing.T) {
	s, state, _ := committedOverrideFixture(t)
	g := &fakeGraph{principal: 7, nodes: []Node{{ID: 42, Name: rootName(state), Type: rootType, Owner: 7}, {ID: 99, Name: "Explicit replacement", Type: "knowledge", Owner: 7}}}
	replacement, e := g.Read(context.Background(), 99)
	if e != nil || replacement.Owner != 7 {
		t.Fatal("replacement fixture not reached")
	}
	before, _ := s.read("manifest.json")
	t.Setenv("PROCESSOR_WORKFLOW_ROOT", "99")
	selected, e := s.Reconcile(context.Background(), g, state.GraphURL)
	if e != nil || selected.Root != 99 || g.creates != 0 {
		t.Fatal("valid root override refused")
	}
	after, _ := s.read("manifest.json")
	if string(before) != string(after) {
		t.Fatal("reconciliation override changed generated default")
	}
}
func projectedFixture(t *testing.T, source Store) string {
	t.Helper()
	dir := t.TempDir()
	generation := "..2026_12_14_120000"
	if os.Mkdir(filepath.Join(dir, generation), 0755) != nil {
		t.Fatal("projection directory")
	}
	for _, name := range []string{"instance", "divoid-key", "workflow-token", "manifest.json"} {
		body, e := source.read(name)
		if e != nil {
			t.Fatal("source state")
		}
		if os.WriteFile(filepath.Join(dir, generation, name), body, 0600) != nil {
			t.Fatal("projection file")
		}
		if os.Symlink(filepath.Join("..data", name), filepath.Join(dir, name)) != nil {
			t.Fatal("projection entry")
		}
	}
	if os.Symlink(generation, filepath.Join(dir, "..data")) != nil {
		t.Fatal("projection data link")
	}
	info, e := os.Lstat(filepath.Join(dir, "manifest.json"))
	if e != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("actual projection not reached")
	}
	return dir
}
func TestRuntimeExplicitAtomicWriterProjection(t *testing.T) {
	source, _, _ := committedOverrideFixture(t)
	if _, _, e := source.runtime(context.Background()); e != nil {
		t.Fatal("regular control refused")
	}
	dir := projectedFixture(t, source)
	t.Setenv("PROCESSOR_SETUP_STATE_MODE", "projected")
	if _, _, e := (Store{Dir: dir}).runtime(context.Background()); e != nil {
		t.Fatal("read-only projection refused")
	}
	if _, e := os.Lstat(filepath.Join(dir, ".lock")); !os.IsNotExist(e) {
		t.Fatal("projection wrote lock")
	}
}
func TestExplicitFileAtomicWriterProjection(t *testing.T) {
	source, _, _ := committedOverrideFixture(t)
	dir := projectedFixture(t, source)
	t.Setenv("PROCESSOR_SETUP_STATE_MODE", "projected")
	t.Setenv("PROCESSOR_MODEL_KEY_FILE", filepath.Join(dir, "divoid-key"))
	expected, _ := source.secret("divoid-key")
	value, present, e := resolveSecret("PROCESSOR_MODEL_KEY")
	if e != nil || !present || value != expected {
		t.Fatal("named projected secret refused")
	}
}
