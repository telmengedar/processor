package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Serving struct{ Auth *LocalAuth }

func setting(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}
func storeFromEnv() Store {
	return Store{Dir: setting("PROCESSOR_SETUP_DIR", "/var/lib/processor-setup")}
}
func graphOrigin() (string, error) {
	v := setting("PROCESSOR_DIVOID_URL", "http://divoid:80")
	u, e := url.Parse(v)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", ErrState
	}
	return v, nil
}
func resolveSecret(key string) (string, bool, error) {
	value, present := os.LookupEnv(key)
	file, hasFile := os.LookupEnv(key + "_FILE")
	if present && hasFile {
		return "", false, ErrState
	}
	if present {
		if value == "" {
			return "", false, ErrState
		}
		return value, true, nil
	}
	if !hasFile {
		return "", false, nil
	}
	if file == "" {
		return "", false, ErrState
	}
	info, e := os.Lstat(file)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", false, ErrState
	}
	f, e := os.Open(file)
	if e != nil {
		return "", false, ErrState
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !os.SameFile(info, opened) {
		return "", false, ErrState
	}
	b, e := io.ReadAll(io.LimitReader(f, 8193))
	if e != nil || len(b) == 0 || len(b) > 8192 {
		return "", false, ErrState
	}
	return string(b), true, nil
}

// selected uses an explicit credential without rotating the durable generated default.
// Graph identity is verified separately before any selected Graph credential is used.
func (s Store) selected(key, name string) (string, error) {
	value, present, e := resolveSecret(key)
	if e != nil {
		return "", e
	}
	if present {
		return value, nil
	}
	return s.secret(name)
}
func (s Store) runtime(ctx context.Context) (State, map[string]string, error) {
	state, e := s.load()
	if e != nil || !state.Prepared || state.Principal <= 0 || state.Root <= 0 {
		return State{}, nil, ErrState
	}
	origin, e := graphOrigin()
	if e != nil || origin != state.GraphURL {
		return State{}, nil, ErrState
	}
	key, e := s.selected("PROCESSOR_DIVOID_KEY", "divoid-key")
	if e != nil {
		return State{}, nil, e
	}
	token, e := s.selected("PROCESSOR_WORKFLOW_TOKEN", "workflow-token")
	if e != nil {
		return State{}, nil, e
	}
	g := HTTPGraph{Origin: origin, Key: key}
	principal, e := g.Principal(ctx)
	if e != nil || principal != state.Principal {
		return State{}, nil, ErrState
	}
	n, e := g.Read(ctx, state.Root)
	if e != nil || !matchesRoot(n, state, principal) {
		return State{}, nil, ErrState
	}
	root := strconv.FormatInt(state.Root, 10)
	if supplied, present := os.LookupEnv("PROCESSOR_WORKFLOW_ROOT"); present && supplied != root {
		return State{}, nil, ErrState
	}
	env := map[string]string{"PROCESSOR_DIVOID_URL": origin, "PROCESSOR_DIVOID_KEY": key, "PROCESSOR_WORKFLOW_TOKEN": token, "PROCESSOR_WORKFLOW_ROOT": root}
	modelKey, present, e := resolveSecret("PROCESSOR_MODEL_KEY")
	if e != nil {
		return State{}, nil, e
	}
	if present {
		env["PROCESSOR_MODEL_KEY"] = modelKey
	}
	_, urlSet := os.LookupEnv("PROCESSOR_MODEL_URL")
	_, idSet := os.LookupEnv("PROCESSOR_MODEL_ID")
	_, protocolSet := os.LookupEnv("PROCESSOR_MODEL_PROTOCOL")
	if !urlSet && !idSet && !protocolSet {
		env["PROCESSOR_MODEL_URL"] = "http://ollama:11434"
		env["PROCESSOR_MODEL_ID"] = "qwen3:0.6b"
		env["PROCESSOR_MODEL_PROTOCOL"] = "ollama"
	} else if !urlSet || !idSet {
		return State{}, nil, ErrState
	}
	return state, env, nil
}

// Run dispatches explicit helper modes. All errors are reduced to nonsecret fixed diagnostics.
func Run(ctx context.Context, args []string, build string, in io.Reader, out io.Writer, serve func(*Serving) int) int {
	if len(args) == 0 {
		fmt.Fprintln(out, "setup mode required")
		return 2
	}
	if args[0] != "workflow" && len(args) != 1 {
		fmt.Fprintln(out, "unexpected setup arguments")
		return 2
	}
	s := storeFromEnv()
	var err error
	switch args[0] {
	case "prepare":
		err = storesFromEnv().Prepare(ctx, build, setting("PROCESSOR_SETUP_BIN_DIR", "/processor-runtime"))
	case "divoid", "divoid-init":
		err = storesFromEnv().bootstrapDiVoid(ctx)
		if err == nil && args[0] == "divoid" {
			var environment []string
			environment, err = storesFromEnv().diVoidEnvironment()
			if err == nil {
				err = execDiVoid(environment)
			}
		}
	case "divoid-health":
		err = storesFromEnv().diVoidHealth(ctx)
	case "model-health":
		err = modelHealth(ctx)
	case "graph":
		var origin, key string
		origin, err = graphOrigin()
		if err == nil {
			key, err = s.selected("PROCESSOR_DIVOID_KEY", "divoid-key")
		}
		if err == nil {
			g := HTTPGraph{Origin: origin, Key: key}
			err = waitRead(ctx, func(ctx context.Context) error { _, e := g.Principal(ctx); return e })
			if err == nil {
				_, err = s.Reconcile(ctx, g, origin)
			}
		}
	case "serve":
		var env map[string]string
		_, env, err = s.runtime(ctx)
		if err == nil {
			var auth *LocalAuth
			auth, err = NewLocalAuth(setting("PROCESSOR_SETUP_ORIGIN", "http://localhost:8080"), env["PROCESSOR_WORKFLOW_TOKEN"])
			if err == nil {
				for k, v := range env {
					os.Setenv(k, v)
				}
				return serve(&Serving{Auth: auth})
			}
		}
	case "health":
		err = boundedProbe(ctx, s.health)
	case "model-ready":
		err = modelReady(ctx)
	case "workflow":
		err = s.workflow(ctx, args[1:], in, out)
	default:
		fmt.Fprintln(out, "unknown setup mode")
		return 2
	}
	if err != nil {
		if err == ErrUpstream {
			fmt.Fprintln(out, "setup blocked: qualified DiVoid bootstrap contract pending")
		} else {
			fmt.Fprintln(out, "setup refused: restore matching private state and database or inspect dependency readiness")
		}
		return 1
	}
	fmt.Fprintln(out, "setup complete")
	return 0
}
func (s Store) health(ctx context.Context) error {
	if healthOrigin() == "" {
		return ErrState
	}
	_, env, e := s.runtime(ctx)
	if e != nil {
		return e
	}
	origin := setting("PROCESSOR_SETUP_ORIGIN", "http://localhost:8080")
	u, e := url.Parse(origin)
	if e != nil {
		return ErrState
	}
	for _, path := range []string{"/health", "/workflow/catalogue"} {
		req, e := http.NewRequestWithContext(ctx, "GET", setting("PROCESSOR_SETUP_HEALTH_URL", "http://127.0.0.1:8080")+path, nil)
		if e != nil {
			return ErrState
		}
		req.Host = u.Host
		req.Header.Set("Authorization", "Bearer "+env["PROCESSOR_WORKFLOW_TOKEN"])
		resp, e := internalClient().Do(req)
		if e != nil {
			return ErrState
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return ErrState
		}
	}
	return nil
}
func (s Store) workflow(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if healthOrigin() == "" {
		return ErrState
	}
	if len(args) != 1 || args[0] != "publish" && args[0] != "run" {
		return ErrState
	}
	_, env, e := s.runtime(ctx)
	if e != nil {
		return e
	}
	body, e := io.ReadAll(io.LimitReader(in, 1<<20+1))
	if e != nil || len(body) > 1<<20 || !json.Valid(body) {
		return ErrState
	}
	path := "/workflow/loops"
	if args[0] == "run" {
		path = "/workflow/runs"
	}
	req, e := http.NewRequestWithContext(ctx, "POST", setting("PROCESSOR_SETUP_HEALTH_URL", "http://127.0.0.1:8080")+path, strings.NewReader(string(body)))
	if e != nil {
		return ErrState
	}
	u, e := url.Parse(setting("PROCESSOR_SETUP_ORIGIN", "http://localhost:8080"))
	if e != nil {
		return ErrState
	}
	req.Host = u.Host
	req.Header.Set("Authorization", "Bearer "+env["PROCESSOR_WORKFLOW_TOKEN"])
	req.Header.Set("Content-Type", "application/json")
	resp, e := internalClient().Do(req)
	if e != nil {
		return ErrState
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if e != nil || len(b) > 1<<20 {
		return ErrState
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ErrState
	}
	var result struct {
		RunID string `json:"runId,omitempty"`
		Loop  struct {
			ID int64 `json:"id"`
		} `json:"loop"`
		Revision struct {
			ID   int64  `json:"id"`
			Hash string `json:"hash"`
		} `json:"revision"`
		Response struct {
			Status string `json:"status"`
		} `json:"response"`
	}
	if json.Unmarshal(b, &result) != nil {
		return ErrState
	}
	return json.NewEncoder(out).Encode(result)
}

func healthOrigin() string {
	value := setting("PROCESSOR_SETUP_HEALTH_URL", "http://127.0.0.1:8080")
	if !isLoopbackOrigin(value) {
		return ""
	}
	return value
}
func isLoopbackOrigin(value string) bool {
	u, e := url.Parse(value)
	if e != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}
