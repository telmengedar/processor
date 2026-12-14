package setup

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

const modelDigest = "7df6b6e09427a769808717c0a93cadc4ae99ed4eb8bf5ca557c90846becea435"

func managedModel() bool {
	return setting("PROCESSOR_MODEL_URL", "http://ollama:11434") == "http://ollama:11434" && setting("PROCESSOR_MODEL_ID", "qwen3:0.6b") == "qwen3:0.6b" && setting("PROCESSOR_MODEL_PROTOCOL", "ollama") == "ollama"
}
func modelReady(ctx context.Context) error {
	if !managedModel() {
		return nil
	}
	return ensureModel(ctx, internalClient(), "http://ollama:11434", "qwen3:0.6b", modelDigest)
}
func modelPresence(ctx context.Context, client *http.Client, target, model, digest string) (bool, bool, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", target+"/api/tags", nil)
	if e != nil {
		return false, false, ErrState
	}
	resp, e := client.Do(req)
	if e != nil {
		return false, false, ErrNotReady
	}
	defer resp.Body.Close()
	if resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504 {
		return false, false, ErrNotReady
	}
	var v struct {
		Models []struct{ Name, Digest string }
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if e != nil || len(b) > 1<<20 || resp.StatusCode != 200 || json.Unmarshal(b, &v) != nil {
		return false, false, ErrState
	}
	for _, m := range v.Models {
		if m.Name == model {
			return true, strings.TrimPrefix(m.Digest, "sha256:") == digest, nil
		}
	}
	return false, false, nil
}
func ensureModel(ctx context.Context, client *http.Client, target, model, digest string) error {
	found, matching := false, false
	e := waitRead(ctx, func(ctx context.Context) error {
		var e error
		found, matching, e = modelPresence(ctx, client, target, model, digest)
		return e
	})
	if e != nil {
		return e
	}
	if found {
		if !matching {
			return ErrState
		}
		return nil
	}
	// Only the explicit download is mutating. Never retry a pull after an uncertain result.
	client.Timeout = 20 * time.Minute
	body, _ := json.Marshal(map[string]any{"model": model, "stream": false})
	req, e := http.NewRequestWithContext(ctx, "POST", target+"/api/pull", strings.NewReader(string(body)))
	if e != nil {
		return ErrState
	}
	req.Header.Set("Content-Type", "application/json")
	resp, e := client.Do(req)
	if e != nil {
		return ErrState
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 8193))
	var answer struct{ Status string }
	if e != nil || len(b) > 8192 || resp.StatusCode != 200 || json.Unmarshal(b, &answer) != nil || answer.Status != "success" {
		return ErrState
	}
	found, matching, e = modelPresence(ctx, client, target, model, digest)
	if e != nil || !found || !matching {
		return ErrState
	}
	return nil
}
