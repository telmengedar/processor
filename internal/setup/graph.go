package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"
)

// BootstrapInput is deliberately not printable: its private paths are an integration seam for the owner contract.
type BootstrapInput struct {
	Directory, Instance string
	Environment         []string `json:"-"`
}

func (BootstrapInput) String() string   { return "private bootstrap input" }
func (BootstrapInput) GoString() string { return "private bootstrap input" }

type BootstrapReceipt struct {
	Instance  string
	Principal int64
}
type EnsurePrincipal func(context.Context, BootstrapInput) (BootstrapReceipt, error)

// OwnerBootstrap is filled only after the DiVoid owner qualifies its idempotent supplied-key contract.
var OwnerBootstrap EnsurePrincipal = func(context.Context, BootstrapInput) (BootstrapReceipt, error) {
	return BootstrapReceipt{}, ErrUpstream
}

type Node struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Owner int64  `json:"ownerId"`
}
type Graph interface {
	Principal(context.Context) (int64, error)
	Find(context.Context, string) ([]Node, error)
	Create(context.Context, string) (int64, error)
	Read(context.Context, int64) (Node, error)
}

const rootType = "processor-setup-root"

func rootName(state State) string { return "Processor setup " + state.Instance }

func matchesRoot(node Node, state State, principal int64) bool {
	name, kind := state.RootName, state.RootType
	if name == "" {
		name = rootName(state)
	}
	if kind == "" {
		kind = rootType
	}
	return node.ID == state.Root && node.Name == name && node.Type == kind && node.Owner == principal
}

// Reconcile only creates a root for a provably new operation. An uncertain absent result never causes a second create.
func (s Store) Reconcile(ctx context.Context, g Graph, origin string) (State, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return State{}, err
	}
	defer unlock()
	state, err := s.load()
	if err != nil {
		return State{}, err
	}
	principal, err := g.Principal(ctx)
	if err != nil || principal <= 0 || !state.Prepared || state.Root > 0 && state.Principal == 0 || state.Principal != 0 && principal != state.Principal {
		return State{}, ErrState
	}
	if state.GraphURL != "" && state.GraphURL != origin {
		return State{}, ErrState
	}
	state.Principal = principal
	name := rootName(state)
	if state.Root > 0 {
		if value, present := os.LookupEnv("PROCESSOR_WORKFLOW_ROOT"); present && value != strconv.FormatInt(state.Root, 10) {
			return State{}, ErrState
		}
		node, e := g.Read(ctx, state.Root)
		if e != nil || !matchesRoot(node, state, principal) {
			return State{}, ErrState
		}
		return state, nil
	}
	if value, present := os.LookupEnv("PROCESSOR_WORKFLOW_ROOT"); present {
		id, e := strconv.ParseInt(value, 10, 64)
		if e != nil || id <= 0 {
			return State{}, ErrState
		}
		node, e := g.Read(ctx, id)
		if e != nil || node.ID != id || node.Owner != principal || node.Name == "" || node.Type == "" {
			return State{}, ErrState
		}
		state.Root = id
		state.RootName = node.Name
		state.RootType = node.Type
		state.GraphURL = origin
		if s.save(state) != nil {
			return State{}, ErrState
		}
		return state, nil
	}
	nodes, err := g.Find(ctx, name)
	if err != nil || len(nodes) > 1 {
		return State{}, ErrState
	}
	if len(nodes) == 0 {
		if _, e := s.read("root-intent"); e == nil {
			return State{}, ErrState
		} else if !errors.Is(e, os.ErrNotExist) {
			return State{}, ErrState
		}
		if s.write("root-intent", []byte(name)) != nil {
			return State{}, ErrState
		}
		id, e := g.Create(ctx, name)
		if e != nil || id <= 0 {
			return State{}, ErrState
		}
		node, e := g.Read(ctx, id)
		if e != nil {
			return State{}, ErrState
		}
		nodes = []Node{node}
	}
	node := nodes[0]
	if node.ID <= 0 || node.Name != name || node.Type != rootType || node.Owner != principal {
		return State{}, ErrState
	}
	state.Root = node.ID
	state.RootName = node.Name
	state.RootType = node.Type
	state.GraphURL = origin
	if s.save(state) != nil {
		return State{}, ErrState
	}
	return state, nil
}

// HTTPGraph uses only the ordinary node and self-read API. It never follows redirects or inherits proxies.
type HTTPGraph struct {
	Origin, Key string
	Client      *http.Client
}

func internalClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return &http.Client{Transport: t, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func (g HTTPGraph) request(ctx context.Context, method, path string, body any, out any) error {
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.Origin+path, bytes.NewReader(b))
	if err != nil {
		return ErrState
	}
	req.Header.Set("Authorization", "Bearer "+g.Key)
	req.Header.Set("Content-Type", "application/json")
	client := g.Client
	if client == nil {
		client = internalClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		if method == "GET" {
			return ErrNotReady
		}
		return ErrState
	}
	defer resp.Body.Close()
	if method == "GET" && (resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504) {
		return ErrNotReady
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ErrState
	}
	if out == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, out) != nil {
		return ErrState
	}
	return nil
}
func (g HTTPGraph) Principal(ctx context.Context) (int64, error) {
	var p struct {
		ID          int64    `json:"id"`
		Enabled     bool     `json:"enabled"`
		Permissions []string `json:"permissions"`
	}
	if e := g.request(ctx, "GET", "/api/users/me", nil, &p); e != nil {
		return 0, e
	}
	if !p.Enabled {
		return 0, ErrState
	}
	read, write := false, false
	admin := false
	for _, v := range p.Permissions {
		read = read || v == "read"
		write = write || v == "write"
		admin = admin || v == "admin"
	}
	if !read || !write || admin {
		return 0, ErrState
	}
	return p.ID, nil
}
func (g HTTPGraph) Find(ctx context.Context, name string) ([]Node, error) {
	var page struct {
		Result   []Node `json:"result"`
		Continue *int   `json:"continue"`
	}
	q := url.Values{"name": {name}, "type": {rootType}, "fields": {"id,name,type,ownerId"}, "count": {"2"}}
	if g.request(ctx, "GET", "/api/nodes?"+q.Encode(), nil, &page) != nil || page.Continue != nil {
		return nil, ErrState
	}
	return page.Result, nil
}
func (g HTTPGraph) Create(ctx context.Context, name string) (int64, error) {
	var n Node
	access := 0
	err := g.request(ctx, "POST", "/api/nodes", map[string]any{"name": name, "type": rootType, "skipEmbedding": true, "access": access}, &n)
	return n.ID, err
}
func (g HTTPGraph) Read(ctx context.Context, id int64) (Node, error) {
	var page struct {
		Result []Node `json:"result"`
	}
	err := g.request(ctx, "GET", "/api/nodes?id="+strconv.FormatInt(id, 10)+"&fields=id,name,type,ownerId", nil, &page)
	if err != nil || len(page.Result) != 1 {
		return Node{}, ErrState
	}
	return page.Result[0], nil
}
