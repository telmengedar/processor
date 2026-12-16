package setup

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func preparedStores(t *testing.T) Stores {
	t.Helper()
	v := Stores{Processor: Store{Dir: t.TempDir()}, Database: Store{Dir: t.TempDir()}, DiVoid: Store{Dir: t.TempDir()}}
	if e := v.Prepare(context.Background(), "test-build", ""); e != nil {
		t.Fatal(e)
	}
	return v
}
func prepared(t *testing.T) Store { t.Helper(); return preparedStores(t).Processor }
func storeEnv(t *testing.T, v Stores) {
	t.Helper()
	t.Setenv("PROCESSOR_SETUP_DIR", v.Processor.Dir)
	t.Setenv("PROCESSOR_SETUP_DATABASE_DIR", v.Database.Dir)
	t.Setenv("PROCESSOR_SETUP_DIVOID_DIR", v.DiVoid.Dir)
}
func TestPrepareRestartAndCorruption(t *testing.T) {
	s := prepared(t)
	first, e := s.load()
	if e != nil {
		t.Fatal(e)
	}
	key, _ := s.secret("divoid-key")
	if s.Prepare(context.Background(), "test-build", "") != nil {
		t.Fatal("restart failed")
	}
	again, _ := s.load()
	keyAgain, _ := s.secret("divoid-key")
	if first.Instance != again.Instance || key != keyAgain {
		t.Fatal("identity rotated")
	}
	if s.write("workflow-token", []byte("corrupt-sentinel")) != nil {
		t.Fatal("scenario")
	}
	if _, e = s.load(); e == nil {
		t.Fatal("corruption accepted")
	}
	if s.Prepare(context.Background(), "test-build", "") == nil {
		t.Fatal("corruption reset")
	}
}
func TestPreparePartialResumeAndConcurrentLock(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	os.Chmod(s.Dir, 0700)
	if s.write("instance", []byte("durable-seed")) != nil {
		t.Fatal("seed")
	}
	if s.write("divoid-key", []byte("retained-test-sentinel")) != nil {
		t.Fatal("key")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- s.Prepare(context.Background(), "test", "") }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	key, _ := s.secret("divoid-key")
	if key != "retained-test-sentinel" {
		t.Fatal("partial key changed")
	}
	release, e := s.lock(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, e = s.lock(ctx); !errors.Is(e, ErrBusy) {
		t.Fatal("concurrent lock admitted")
	}
	release()
	release, e = s.lock(context.Background())
	if e != nil {
		t.Fatal("kernel release failed")
	}
	release()
}
func TestPrivateStateRejectsSymlinkAndMissingCredential(t *testing.T) {
	s := prepared(t)
	os.Remove(filepath.Join(s.Dir, "divoid-key"))
	if s.Prepare(context.Background(), "test", "") == nil {
		t.Fatal("missing committed key regenerated")
	}
	s = prepared(t)
	outside := filepath.Join(t.TempDir(), "outside")
	os.WriteFile(outside, []byte("outside-sentinel"), 0600)
	os.Remove(filepath.Join(s.Dir, "workflow-token"))
	os.Symlink(outside, filepath.Join(s.Dir, "workflow-token"))
	if _, e := s.load(); e == nil {
		t.Fatal("symlink accepted")
	}
}

type fakeGraph struct {
	principal int64
	nodes     []Node
	creates   int
	lost      bool
}

func (g *fakeGraph) Principal(context.Context) (int64, error)     { return g.principal, nil }
func (g *fakeGraph) Find(context.Context, string) ([]Node, error) { return g.nodes, nil }
func (g *fakeGraph) Create(_ context.Context, name string) (int64, error) {
	g.creates++
	g.nodes = []Node{{ID: 42, Name: name, Type: rootType, Owner: g.principal}}
	if g.lost {
		return 0, ErrState
	}
	return 42, nil
}
func (g *fakeGraph) Read(_ context.Context, id int64) (Node, error) {
	for _, n := range g.nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return Node{}, ErrState
}
func withPrincipal(t *testing.T, s Store) {
	t.Helper()
	state, _ := s.load()
	state.Principal = 7
	if s.save(state) != nil {
		t.Fatal("principal")
	}
}
func TestRootLostReplyRecoveryAndNoDuplicate(t *testing.T) {
	s := prepared(t)
	withPrincipal(t, s)
	g := &fakeGraph{principal: 7, lost: true}
	if _, e := s.Reconcile(context.Background(), g, "http://graph"); e == nil {
		t.Fatal("lost reply accepted")
	}
	if g.creates != 1 {
		t.Fatal("scenario not reached")
	}
	g.lost = false
	state, e := s.Reconcile(context.Background(), g, "http://graph")
	if e != nil || state.Root != 42 || g.creates != 1 {
		t.Fatal("lost reply did not reconcile")
	}
	if _, e = s.Reconcile(context.Background(), g, "http://graph"); e != nil || g.creates != 1 {
		t.Fatal("restart duplicated")
	}
	g.nodes = nil
	if _, e = s.Reconcile(context.Background(), g, "http://graph"); e == nil || g.creates != 1 {
		t.Fatal("missing committed root reset")
	}
}
func TestRootAmbiguousAbsentAndWrongPrincipalRefuse(t *testing.T) {
	for _, kind := range []string{"ambiguous", "absent-intent", "principal", "owner"} {
		t.Run(kind, func(t *testing.T) {
			s := prepared(t)
			withPrincipal(t, s)
			state, _ := s.load()
			g := &fakeGraph{principal: 7}
			switch kind {
			case "ambiguous":
				g.nodes = []Node{{ID: 1}, {ID: 2}}
			case "absent-intent":
				s.write("root-intent", []byte("pending"))
			case "principal":
				g.principal = 8
			case "owner":
				g.nodes = []Node{{ID: 42, Name: rootName(state), Type: rootType, Owner: 8}}
			}
			if _, e := s.Reconcile(context.Background(), g, "http://graph"); e == nil || g.creates != 0 {
				t.Fatal("conflict created or accepted")
			}
		})
	}
}
func request(h http.Handler, method, path, host, origin, site, auth string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+host+path, nil)
	r.Host = host
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if site != "" {
		r.Header.Set("Sec-Fetch-Site", site)
	}
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestLocalCookieTrustAllUnsafeRoutesAndCompatibility(t *testing.T) {
	a, e := NewLocalAuth("http://localhost:8080", "sentinel-bearer")
	if e != nil {
		t.Fatal(e)
	}
	hits := 0
	h := a.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/workflow") && !Accepted(r) {
			w.WriteHeader(401)
			return
		}
		hits++
		w.WriteHeader(204)
	}))
	w := request(h, "GET", "/ui/session", "localhost:8080", "", "none", "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"mode":"cookie"`) {
		t.Fatal("setup signal")
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.Secure {
		t.Fatal("cookie flags")
	}
	for _, path := range []string{"/workflow/runs", "/runs", "/process-runs"} {
		before := hits
		for _, tc := range []struct {
			host, origin, site, auth string
			c                        *http.Cookie
		}{{"evil.example", "", "", "", cookie}, {"localhost:8080", "http://evil.example", "cross-site", "", cookie},
			{"localhost:8080", "http://127.0.0.1:8080", "same-origin", "", cookie}, {"localhost:8080", "", "same-origin", "", cookie}, {"localhost:8080", "http://localhost:8080", "same-origin", "Bearer bad", cookie}, {"localhost:8080", "http://localhost:8080", "same-origin", "", nil}} {
			r := request(h, "POST", path, tc.host, tc.origin, tc.site, tc.auth, tc.c)
			if r.Code < 400 {
				t.Fatal("hostile request admitted")
			}
		}
		if hits != before {
			t.Fatal("blocked request reached native path")
		}
		if request(h, "POST", path, "localhost:8080", "http://localhost:8080", "same-origin", "", cookie).Code != 204 {
			t.Fatal("cookie refused")
		}
		if request(h, "POST", path, "localhost:8080", "", "", "Bearer sentinel-bearer", nil).Code != 204 {
			t.Fatal("bearer refused")
		}
	}
	b, _ := NewLocalAuth("http://localhost:8080", "sentinel-bearer")
	if request(b.Wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("old cookie accepted") })), "POST", "/runs", "localhost:8080", "http://localhost:8080", "same-origin", "", cookie).Code != 401 {
		t.Fatal("session not rotated")
	}
}
func TestSetupFailuresNeverPrintCredentials(t *testing.T) {
	v := preparedStores(t)
	s := v.Processor
	storeEnv(t, v)
	var output bytes.Buffer
	code := Run(context.Background(), []string{"divoid"}, "test", nil, &output, nil)
	if code != 1 || !strings.Contains(output.String(), "setup refused") {
		t.Fatal("bootstrap failure not contained")
	}
	for _, name := range secretNames {
		key, _ := s.secret(name)
		if strings.Contains(output.String(), key) {
			t.Fatal("secret printed")
		}
	}
}
func TestSecretFileConflictAndPrivateMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	os.WriteFile(path, []byte("sentinel"), 0600)
	t.Setenv("PROCESSOR_MODEL_KEY_FILE", path)
	if v, ok, e := resolveSecret("PROCESSOR_MODEL_KEY"); e != nil || !ok || v != "sentinel" {
		t.Fatal("file failed")
	}
	t.Setenv("PROCESSOR_MODEL_KEY", "sentinel")
	if _, _, e := resolveSecret("PROCESSOR_MODEL_KEY"); e == nil {
		t.Fatal("ambiguous forms accepted")
	}
}
