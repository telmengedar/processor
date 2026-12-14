package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

var ErrNotReady = errors.New("setup dependency is not ready")

// waitRead repeats only non-mutating readiness observations; identity, auth and parsing failures are terminal.
func waitRead(parent context.Context, read func(context.Context) error) error {
	bound, e := time.ParseDuration(setting("PROCESSOR_SETUP_WAIT", "10m"))
	if e != nil || bound <= 0 || bound > time.Hour {
		return ErrState
	}
	ctx, cancel := context.WithTimeout(parent, bound)
	defer cancel()
	for {
		e := read(ctx)
		if e == nil {
			return nil
		}
		if !errors.Is(e, ErrNotReady) {
			return e
		}
		select {
		case <-ctx.Done():
			return ErrNotReady
		case <-time.After(200 * time.Millisecond):
		}
	}
}
func boundedProbe(parent context.Context, read func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	return read(ctx)
}
func modelHealth(ctx context.Context) error {
	if !managedModel() {
		return nil
	}
	return boundedProbe(ctx, func(ctx context.Context) error {
		found, matching, e := modelPresence(ctx, internalClient(), "http://ollama:11434", "qwen3:0.6b", modelDigest)
		if e != nil {
			return e
		}
		if !found || !matching {
			return ErrState
		}
		return nil
	})
}
func (v Stores) bootstrapDiVoid(ctx context.Context) error {
	unlock, e := v.DiVoid.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	seed, e := v.privateState()
	if e != nil {
		return e
	}
	environment, e := v.diVoidEnvironment()
	if e != nil {
		return e
	}
	receipt, e := OwnerBootstrap(ctx, BootstrapInput{Directory: v.DiVoid.Dir, Instance: seed.Instance, Environment: environment})
	if e != nil {
		return e
	}
	if receipt.Instance != seed.Instance || receipt.Principal <= 0 {
		return ErrState
	}
	if previous, e := v.DiVoid.read("bootstrap-receipt.json"); e == nil {
		var old BootstrapReceipt
		if decodeReceipt(previous, &old) != nil || old != receipt {
			return ErrState
		}
	} else if !isAbsent(e) {
		return ErrState
	}
	if saveReceipt(v.DiVoid, receipt) != nil {
		return ErrState
	}

	return nil
}
func (v Stores) diVoidHealth(ctx context.Context) error {
	seed, e := v.privateState()
	if e != nil {
		return e
	}
	receipt, e := loadReceipt(v.DiVoid)
	if e != nil || receipt.Instance != seed.Instance {
		return ErrState
	}
	key, e := v.DiVoid.secret("divoid-key")
	if e != nil {
		return e
	}
	origin := setting("PROCESSOR_SETUP_DIVOID_HEALTH_URL", "http://127.0.0.1:80")
	if !isLoopbackOrigin(origin) {
		return ErrState
	}
	return boundedProbe(ctx, func(ctx context.Context) error {
		p, e := (HTTPGraph{Origin: origin, Key: key}).Principal(ctx)
		if e != nil || p != receipt.Principal {
			return ErrState
		}
		return nil
	})
}
func decodeReceipt(b []byte, r *BootstrapReceipt) error {
	if json.Unmarshal(b, r) != nil || r.Instance == "" || r.Principal <= 0 {
		return ErrState
	}
	return nil
}
func saveReceipt(s Store, r BootstrapReceipt) error {
	b, _ := json.Marshal(r)
	return s.write("bootstrap-receipt.json", b)
}
func loadReceipt(s Store) (BootstrapReceipt, error) {
	var r BootstrapReceipt
	b, e := s.read("bootstrap-receipt.json")
	if e != nil {
		return r, ErrState
	}
	return r, decodeReceipt(b, &r)
}
func isAbsent(e error) bool { return errors.Is(e, os.ErrNotExist) }

// diVoidEnvironment is inherited only by the owner CLI/host. It is never printed or placed in argv.
func (v Stores) diVoidEnvironment() ([]string, error) {
	password, e := v.Database.secret("db-password")
	if e != nil {
		return nil, e
	}
	pepper, e := v.DiVoid.secret("divoid-pepper")
	if e != nil {
		return nil, e
	}
	for _, key := range []string{"Database__Type", "Database__Host", "Database__Port", "Database__Instance", "Database__User", "Database__Password", "DIVOID_KEY_PEPPER", "Keycloak__Audience"} {
		if value, present := os.LookupEnv(key); present && value == "" {
			return nil, ErrState
		}
	}
	if value, present := os.LookupEnv("Auth__Enabled"); present && value != "true" {
		return nil, ErrState
	}
	environment := os.Environ()
	for key, value := range map[string]string{"Database__Password": password, "DIVOID_KEY_PEPPER": pepper, "Auth__Enabled": "true"} {
		if _, present := os.LookupEnv(key); !present {
			environment = append(environment, key+"="+value)
		}
	}
	return environment, nil
}
