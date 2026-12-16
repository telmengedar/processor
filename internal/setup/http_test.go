package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelReadinessOnlyMetadataPullAndDigest(t *testing.T) {
	pulls, chats := 0, 0
	installed := false
	digest := "expected"
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			if installed {
				json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "fixture", "digest": digest}}})
			} else {
				w.Write([]byte(`{"models":[]}`))
			}
		case "/api/pull":
			pulls++
			installed = true
			w.Write([]byte(`{"status":"success"}`))
		default:
			chats++
			w.WriteHeader(500)
		}
	}))
	defer fake.Close()
	if ensureModel(context.Background(), internalClient(), fake.URL, "fixture", "expected") != nil || pulls != 1 || chats != 0 {
		t.Fatal("download/readback failed")
	}
	if ensureModel(context.Background(), internalClient(), fake.URL, "fixture", "expected") != nil || pulls != 1 {
		t.Fatal("cached model pulled")
	}
	digest = "mismatch"
	if ensureModel(context.Background(), internalClient(), fake.URL, "fixture", "expected") == nil || pulls != 1 || chats != 0 {
		t.Fatal("mismatch overwritten")
	}
	t.Setenv("PROCESSOR_MODEL_URL", fake.URL)
	if modelReady(context.Background()) != nil || pulls != 1 || chats != 0 {
		t.Fatal("external endpoint queried")
	}
}
func TestHTTPGraphNoProxyRedirectAndNativeCRUD(t *testing.T) {
	calls := 0
	redirect := false
	var target string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if redirect {
			http.Redirect(w, r, target, 302)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fake-key" {
			t.Error("auth not attached")
		}
		switch r.URL.Path {
		case "/api/users/me":
			w.Write([]byte(`{"id":7,"enabled":true,"permissions":["read","write"]}`))
		case "/api/nodes":
			if r.Method == "POST" {
				w.Write([]byte(`{"id":42}`))
			} else {
				w.Write([]byte(`{"result":[{"id":42,"name":"fixture","type":"processor-setup-root","ownerId":7}]}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer fake.Close()
	target = fake.URL + "/forbidden"
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	client := internalClient()
	if client.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("proxy inherited")
	}
	g := HTTPGraph{Origin: fake.URL, Key: "fake-key", Client: client}
	if id, e := g.Principal(context.Background()); e != nil || id != 7 {
		t.Fatal("principal")
	}
	if id, e := g.Create(context.Background(), "fixture"); e != nil || id != 42 {
		t.Fatal("create")
	}
	if nodes, e := g.Find(context.Background(), "fixture"); e != nil || len(nodes) != 1 {
		t.Fatal("find")
	}
	if n, e := g.Read(context.Background(), 42); e != nil || n.Owner != 7 {
		t.Fatal("read")
	}
	redirect = true
	before := calls
	if _, e := g.Principal(context.Background()); e == nil || calls-before != 1 {
		t.Fatal("redirect followed")
	}
}
func TestRuntimeEnvPreservesExternalConfigurationAndIdentity(t *testing.T) {
	s := prepared(t)
	withPrincipal(t, s)
	state, _ := s.load()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/users/me" {
			w.Write([]byte(`{"id":7,"enabled":true,"permissions":["read","write"]}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"result": []Node{{ID: 42, Name: rootName(state), Type: rootType, Owner: 7}}})
	}))
	defer fake.Close()
	state.Root = 42
	state.GraphURL = fake.URL
	s.save(state)
	t.Setenv("PROCESSOR_DIVOID_URL", fake.URL)
	_, env, e := s.runtime(context.Background())
	if e != nil || env["PROCESSOR_MODEL_PROTOCOL"] != "ollama" || env["PROCESSOR_WORKFLOW_ROOT"] != "42" {
		t.Fatal("default resolution")
	}
	if _, present := env["PROCESSOR_MODEL_KEY"]; present {
		t.Fatal("optional key created")
	}
	t.Setenv("PROCESSOR_MODEL_URL", "http://external-model/v1")
	t.Setenv("PROCESSOR_MODEL_ID", "external-model")
	t.Setenv("PROCESSOR_MODEL_OPENAI_PROFILE", `{"version":1,"auth":"none"}`)
	_, env, e = s.runtime(context.Background())
	if e != nil || env["PROCESSOR_MODEL_URL"] != "" || env["PROCESSOR_MODEL_PROTOCOL"] != "" {
		t.Fatal("external inputs replaced")
	}
	t.Setenv("PROCESSOR_WORKFLOW_ROOT", "999")
	if _, _, e = s.runtime(context.Background()); e == nil {
		t.Fatal("root conflict accepted")
	}
}
func TestOwnerContractReceiptConflictAndSafeCommandErrors(t *testing.T) {
	v := preparedStores(t)
	s := v.Processor
	storeEnv(t, v)
	old := OwnerBootstrap
	defer func() { OwnerBootstrap = old }()
	OwnerBootstrap = func(context.Context, BootstrapInput) (BootstrapReceipt, error) {
		return BootstrapReceipt{Instance: "wrong", Principal: 7}, nil
	}
	var out bytes.Buffer
	if Run(context.Background(), []string{"divoid"}, "test", nil, &out, nil) != 1 {
		t.Fatal("conflicting receipt accepted")
	}
	state, _ := s.load()
	if state.Principal != 0 {
		t.Fatal("conflict committed")
	}
	if _, e := NewLocalAuth("http://evil.example:8080", "sentinel"); e == nil {
		t.Fatal("public origin accepted")
	}
	t.Setenv("PROCESSOR_SETUP_HEALTH_URL", "http://evil.example")
	if healthOrigin() != "" {
		t.Fatal("health credential target not bounded")
	}
	for _, name := range secretNames {
		key, _ := s.secret(name)
		if strings.Contains(out.String(), key) {
			t.Fatal("command exposed secret")
		}
	}
}
