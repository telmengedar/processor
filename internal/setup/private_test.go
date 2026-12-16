package setup

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestThreePrivateStoresSeparateRestartAndMissingState(t *testing.T) {
	v := preparedStores(t)
	state, e := v.Processor.load()
	if e != nil || !state.Prepared {
		t.Fatal("manifest not committed")
	}
	key, _ := v.Processor.secret("divoid-key")
	copyKey, _ := v.DiVoid.secret("divoid-key")
	if key != copyKey {
		t.Fatal("principal key copy differs")
	}
	for _, name := range []string{"db-password", "divoid-pepper", "private.json", "bootstrap-receipt.json"} {
		if _, e := os.Lstat(filepath.Join(v.Processor.Dir, name)); !os.IsNotExist(e) {
			t.Fatal("service-private data reached app store")
		}
	}
	for _, name := range []string{"workflow-token", "manifest.json"} {
		if _, e := os.Lstat(filepath.Join(v.DiVoid.Dir, name)); !os.IsNotExist(e) {
			t.Fatal("app data reached DiVoid store")
		}
	}
	seed, _ := v.privateState()
	if v.Prepare(context.Background(), "test-build", "") != nil {
		t.Fatal("restart failed")
	}
	again, _ := v.privateState()
	if seed != again {
		t.Fatal("private identity rotated")
	}
	os.Remove(filepath.Join(v.Database.Dir, "db-password"))
	if v.Prepare(context.Background(), "test-build", "") == nil {
		t.Fatal("missing committed DB password regenerated")
	}
	if _, e := os.Lstat(filepath.Join(v.Database.Dir, "db-password")); !os.IsNotExist(e) {
		t.Fatal("missing password recreated")
	}
}
func TestThreeStorePartialResumeAndMismatch(t *testing.T) {
	v := Stores{Processor: Store{Dir: t.TempDir()}, Database: Store{Dir: t.TempDir()}, DiVoid: Store{Dir: t.TempDir()}}
	if e := v.Processor.Prepare(context.Background(), "test", ""); e != nil {
		t.Fatal(e)
	}
	if v.Prepare(context.Background(), "test", "") != nil {
		t.Fatal("pre-service prepare did not resume")
	}
	if v.DiVoid.write("instance", []byte("foreign-instance")) != nil {
		t.Fatal("fixture")
	}
	if v.Prepare(context.Background(), "test", "") == nil {
		t.Fatal("foreign private store adopted")
	}
	if _, e := v.privateState(); e == nil {
		t.Fatal("mismatch accepted")
	}
	for _, pair := range []Stores{{Processor: v.Processor, Database: v.Processor, DiVoid: v.DiVoid}, {Processor: v.Processor, Database: Store{Dir: filepath.Join(v.Processor.Dir, "db")}, DiVoid: v.DiVoid}} {
		if pair.Prepare(context.Background(), "test", "") == nil {
			t.Fatal("shared/nested stores accepted")
		}
	}
}
func TestPrivateStorePermissions(t *testing.T) {
	v := preparedStores(t)
	for _, s := range []Store{v.Processor, v.Database, v.DiVoid} {
		info, e := os.Lstat(s.Dir)
		if e != nil || info.Mode().Perm() != 0700 {
			t.Fatal("directory mode")
		}
		entries, _ := os.ReadDir(s.Dir)
		for _, entry := range entries {
			info, e := os.Lstat(filepath.Join(s.Dir, entry.Name()))
			if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
				t.Fatal("private file mode")
			}
		}
	}
}
func TestReadinessPollOnlyTransientSafeReads(t *testing.T) {
	t.Setenv("PROCESSOR_SETUP_WAIT", "1s")
	calls := 0
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" {
			t.Error("mutating readiness request")
		}
		if calls < 3 {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte(`{"id":7,"enabled":true,"permissions":["read","write"]}`))
	}))
	defer fake.Close()
	g := HTTPGraph{Origin: fake.URL, Key: "fixture"}
	if waitRead(context.Background(), func(ctx context.Context) error { _, e := g.Principal(ctx); return e }) != nil || calls != 3 {
		t.Fatal("transient reads did not recover")
	}
	terminal := 0
	if waitRead(context.Background(), func(context.Context) error { terminal++; return ErrState }) == nil || terminal != 1 {
		t.Fatal("terminal identity error retried")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if !errors.Is(waitRead(ctx, func(context.Context) error { return ErrNotReady }), ErrNotReady) {
		t.Fatal("readiness deadline ignored")
	}
}
func TestReadOnlyAppStateValidationNeverCreatesLockOrWrites(t *testing.T) {
	s := prepared(t)
	state, _ := s.load()
	state.Principal = 7
	state.Root = 42
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("read-only runtime wrote Graph")
		}
		if r.URL.Path == "/api/users/me" {
			w.Write([]byte(`{"id":7,"enabled":true,"permissions":["read","write"]}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"result": []Node{{ID: 42, Name: rootName(state), Type: rootType, Owner: 7}}})
	}))
	defer fake.Close()
	state.GraphURL = fake.URL
	s.save(state)
	t.Setenv("PROCESSOR_DIVOID_URL", fake.URL)
	before, _ := os.ReadDir(s.Dir)
	if os.Remove(filepath.Join(s.Dir, ".lock")) != nil {
		t.Fatal("fixture lock")
	}
	os.Chmod(s.Dir, 0500)
	defer os.Chmod(s.Dir, 0700)
	if _, _, e := s.runtime(context.Background()); e != nil {
		t.Fatal("read-only runtime failed")
	}
	if _, e := os.Lstat(filepath.Join(s.Dir, ".lock")); !os.IsNotExist(e) {
		t.Fatal("runtime created lock")
	}
	after, _ := os.ReadDir(s.Dir)
	if len(after) != len(before)-1 {
		t.Fatal("runtime wrote state")
	}
}
func TestOwnerReceiptLivesOnlyInDiVoidStoreAndRetryStable(t *testing.T) {
	v := preparedStores(t)
	seed, _ := v.privateState()
	old := OwnerBootstrap
	defer func() { OwnerBootstrap = old }()
	calls := 0
	t.Setenv("Database__Password", "")
	os.Unsetenv("Database__Password")
	t.Setenv("DIVOID_KEY_PEPPER", "")
	os.Unsetenv("DIVOID_KEY_PEPPER")
	OwnerBootstrap = func(_ context.Context, input BootstrapInput) (BootstrapReceipt, error) {
		calls++
		if input.Directory != v.DiVoid.Dir || input.Instance != seed.Instance {
			t.Fatal("owner received app store")
		}
		return BootstrapReceipt{Instance: seed.Instance, Principal: 7}, nil
	}
	if v.bootstrapDiVoid(context.Background()) != nil || v.bootstrapDiVoid(context.Background()) != nil || calls != 2 {
		t.Fatal("idempotent owner seam failed")
	}
	receipt, e := loadReceipt(v.DiVoid)
	if e != nil || receipt.Principal != 7 {
		t.Fatal("owner receipt not durable")
	}
	if _, e := os.Stat(filepath.Join(v.Processor.Dir, "bootstrap-receipt.json")); !os.IsNotExist(e) {
		t.Fatal("owner receipt in app store")
	}
	OwnerBootstrap = func(context.Context, BootstrapInput) (BootstrapReceipt, error) {
		return BootstrapReceipt{Instance: seed.Instance, Principal: 8}, nil
	}
	if v.bootstrapDiVoid(context.Background()) == nil {
		t.Fatal("receipt identity changed")
	}
}

func TestExplicitRootIsReadBackWithoutCreate(t *testing.T) {
	s := prepared(t)
	g := &fakeGraph{principal: 7, nodes: []Node{{ID: 99, Owner: 7, Name: "Explicit container", Type: "knowledge"}}}
	t.Setenv("PROCESSOR_WORKFLOW_ROOT", "99")
	state, e := s.Reconcile(context.Background(), g, "http://graph")
	if e != nil || state.Root != 99 || g.creates != 0 {
		t.Fatal("valid explicit root not used")
	}
	t.Setenv("PROCESSOR_WORKFLOW_ROOT", "100")
	if _, e = s.Reconcile(context.Background(), g, "http://graph"); e == nil || g.creates != 0 {
		t.Fatal("committed identity changed")
	}
}
func TestRuntimeCredentialOverridesValidateSameIdentity(t *testing.T) {
	s := prepared(t)
	state, _ := s.load()
	state.Principal = 7
	state.Root = 42
	oldKey, _ := s.secret("divoid-key")
	oldToken, _ := s.secret("workflow-token")
	principal := 7
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer replacement-key" {
			t.Error("explicit credential not used")
		}
		if r.URL.Path == "/api/users/me" {
			json.NewEncoder(w).Encode(map[string]any{"id": principal, "enabled": true, "permissions": []string{"read", "write"}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"result": []Node{{ID: 42, Name: rootName(state), Type: rootType, Owner: 7}}})
	}))
	defer fake.Close()
	state.GraphURL = fake.URL
	s.save(state)
	t.Setenv("PROCESSOR_DIVOID_URL", fake.URL)
	t.Setenv("PROCESSOR_DIVOID_KEY", "replacement-key")
	t.Setenv("PROCESSOR_WORKFLOW_TOKEN", "replacement-token")
	_, env, e := s.runtime(context.Background())
	if e != nil || env["PROCESSOR_DIVOID_KEY"] != "replacement-key" || env["PROCESSOR_WORKFLOW_TOKEN"] != "replacement-token" {
		t.Fatal("same-identity override refused")
	}
	retainedKey, _ := s.secret("divoid-key")
	retainedToken, _ := s.secret("workflow-token")
	if retainedKey != oldKey || retainedToken != oldToken {
		t.Fatal("override rewrote generated defaults")
	}
	principal = 8
	if _, _, e = s.runtime(context.Background()); e == nil {
		t.Fatal("foreign replacement identity accepted")
	}
}

func TestDiVoidInitIsOneShotAndNativeDBConfigurationPreserved(t *testing.T) {
	v := preparedStores(t)
	storeEnv(t, v)
	seed, _ := v.privateState()
	old := OwnerBootstrap
	defer func() { OwnerBootstrap = old }()
	expected := map[string]string{"Database__Type": "PostgreSQL", "Database__Host": "external-db", "Database__Port": "5432", "Database__Instance": "external-instance", "Database__User": "external-user", "Database__Password": "supplied-private-password"}
	for key, value := range expected {
		t.Setenv(key, value)
	}
	calls := 0
	OwnerBootstrap = func(_ context.Context, input BootstrapInput) (BootstrapReceipt, error) {
		calls++
		env := map[string]string{}
		for _, line := range input.Environment {
			p := strings.SplitN(line, "=", 2)
			if len(p) == 2 {
				env[p[0]] = p[1]
			}
		}
		for key, value := range expected {
			if env[key] != value {
				t.Fatal("native DB setting replaced")
			}
		}
		if env["DIVOID_KEY_PEPPER"] == "" || env["Auth__Enabled"] != "true" {
			t.Fatal("private defaults absent")
		}
		return BootstrapReceipt{Instance: seed.Instance, Principal: 7}, nil
	}
	var out strings.Builder
	if Run(context.Background(), []string{"divoid-init"}, "test", nil, &out, nil) != 0 || calls != 1 {
		t.Fatal("init did not exit after one ensure")
	}
	if _, present := os.LookupEnv("DIVOID_KEY_PEPPER"); present {
		t.Fatal("private child environment leaked to parent")
	}
	t.Setenv("Database__Host", "")
	if Run(context.Background(), []string{"divoid-init"}, "test", nil, &out, nil) == 0 || calls != 1 {
		t.Fatal("invalid native configuration reached ensure")
	}
}
func TestGraphPhaseWaitReadbackAndRootOnlyWithoutModelCalls(t *testing.T) {
	v := preparedStores(t)
	storeEnv(t, v)
	state, _ := v.Processor.load()
	posts, models := 0, 0
	created := false
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users/me":
			w.Write([]byte(`{"id":7,"enabled":true,"permissions":["read","write"]}`))
		case "/api/nodes":
			if r.Method == "POST" {
				posts++
				created = true
				w.Write([]byte(`{"id":42}`))
				return
			}
			if !created {
				w.Write([]byte(`{"result":[]}`))
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"result": []Node{{ID: 42, Name: rootName(state), Type: rootType, Owner: 7}}})
		default:
			models++
			w.WriteHeader(500)
		}
	}))
	defer fake.Close()
	t.Setenv("PROCESSOR_DIVOID_URL", fake.URL)
	var out strings.Builder
	for range 2 {
		if Run(context.Background(), []string{"graph"}, "test", nil, &out, nil) != 0 {
			t.Fatal("graph phase failed")
		}
	}
	after, e := v.Processor.load()
	if e != nil || after.Principal != 7 || after.Root != 42 || posts != 1 || models != 0 {
		t.Fatal("graph phase duplicated or seeded more than root")
	}
}

func TestRuntimeBinaryCannotOverlapPrivateVolumes(t *testing.T) {
	v := preparedStores(t)
	for _, path := range []string{v.Processor.Dir, filepath.Join(v.Database.Dir, "bin"), filepath.Dir(v.DiVoid.Dir)} {
		if v.Prepare(context.Background(), "test", path) == nil {
			t.Fatal("binary path overlaps private mount")
		}
	}
	bin := t.TempDir()
	if v.Prepare(context.Background(), "test", bin) != nil {
		t.Fatal("binary copy failed")
	}
	info, e := os.Stat(filepath.Join(bin, "processor"))
	if e != nil || info.Mode().Perm() != 0755 {
		t.Fatal("binary mode")
	}
}
