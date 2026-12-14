package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Stores identifies three independently mounted private volumes. Only Prepare sees all three.
type Stores struct{ Processor, Database, DiVoid Store }

func storesFromEnv() Stores {
	return Stores{Processor: storeFromEnv(), Database: Store{Dir: setting("PROCESSOR_SETUP_DATABASE_DIR", "/var/lib/processor-setup-db")}, DiVoid: Store{Dir: setting("PROCESSOR_SETUP_DIVOID_DIR", "/var/lib/processor-setup-divoid")}}
}

type privateSeed struct {
	Version      int    `json:"version"`
	Instance     string `json:"instance"`
	KeyHash      string `json:"keyHash"`
	PepperHash   string `json:"pepperHash"`
	PasswordHash string `json:"passwordHash"`
}

func (v Stores) distinct() bool {
	a, _ := filepath.Abs(v.Processor.Dir)
	b, _ := filepath.Abs(v.Database.Dir)
	c, _ := filepath.Abs(v.DiVoid.Dir)
	return a != b && a != c && b != c && !within(a, b) && !within(a, c) && !within(b, a) && !within(b, c) && !within(c, a) && !within(c, b)
}
func within(parent, child string) bool {
	rel, e := filepath.Rel(parent, child)
	return e == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func createOrVerify(s Store, name, value string, allowMissing bool) error {
	b, e := s.read(name)
	if e == nil {
		if string(b) != value {
			return ErrState
		}
		return nil
	}
	if !allowMissing || !errors.Is(e, os.ErrNotExist) {
		return ErrState
	}
	return s.write(name, []byte(value))
}
func privateSecret(s Store, name, input string, allowMissing bool) (string, error) {
	b, e := s.read(name)
	if e == nil {
		if len(b) == 0 {
			return "", ErrState
		}
		value, present, e := resolveSecret(input)
		if e != nil || present && value != string(b) {
			return "", ErrState
		}
		return string(b), nil
	}
	if !allowMissing || !errors.Is(e, os.ErrNotExist) {
		return "", ErrState
	}
	value, present, e := resolveSecret(input)
	if e != nil {
		return "", ErrState
	}
	if !present {
		value = newSecret()
	}
	if s.write(name, []byte(value)) != nil {
		return "", ErrState
	}
	return value, nil
}

// Prepare holds the canonical exclusive lock until every private volume and manifest is durable.
func (v Stores) Prepare(ctx context.Context, build, binDir string) error {
	if !v.distinct() {
		return ErrState
	}
	if binDir != "" {
		bin, _ := filepath.Abs(binDir)
		for _, store := range []Store{v.Processor, v.Database, v.DiVoid} {
			private, _ := filepath.Abs(store.Dir)
			if bin == private || within(bin, private) || within(private, bin) {
				return ErrState
			}
		}
	}
	if ensureDirectory(v.Processor.Dir) != nil {
		return ErrState
	}
	unlock, e := v.Processor.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	if v.Processor.prepareLocked(build, binDir) != nil {
		return ErrState
	}
	state, e := v.Processor.load()
	if e != nil {
		return e
	}
	if ensureDirectory(v.Database.Dir) != nil || ensureDirectory(v.DiVoid.Dir) != nil {
		return ErrState
	}
	if state.Prepared {
		private, e := v.privateState()
		key, kerr := v.Processor.secret("divoid-key")
		if e != nil || kerr != nil || private.Instance != state.Instance || private.KeyHash != fingerprint([]byte(key)) {
			return ErrState
		}
		return v.Processor.prepareOwnership()
	}
	key, e := v.Processor.secret("divoid-key")
	if e != nil {
		return e
	}
	if createOrVerify(v.DiVoid, "instance", state.Instance, true) != nil || createOrVerify(v.DiVoid, "divoid-key", key, true) != nil {
		return ErrState
	}
	_, seedErr := v.DiVoid.read("private.json")
	allow := errors.Is(seedErr, os.ErrNotExist)
	password, e := privateSecret(v.Database, "db-password", "PROCESSOR_SETUP_DB_PASSWORD", allow)
	if e != nil {
		return e
	}
	pepper, e := privateSecret(v.DiVoid, "divoid-pepper", "PROCESSOR_SETUP_DIVOID_PEPPER", allow)
	if e != nil {
		return e
	}
	expected := privateSeed{Version: 1, Instance: state.Instance, KeyHash: fingerprint([]byte(key)), PepperHash: fingerprint([]byte(pepper)), PasswordHash: fingerprint([]byte(password))}
	if allow {
		b, _ := json.Marshal(expected)
		if v.DiVoid.write("private.json", b) != nil {
			return ErrState
		}
	} else {
		actual, e := v.privateState()
		if e != nil || actual != expected {
			return ErrState
		}
	}
	// New mounts are private to root for database/DiVoid. Application paths alone are delegated to65532.
	if os.Geteuid() == 0 {
		for _, s := range []Store{v.Database, v.DiVoid} {
			if os.Chown(s.Dir, 0, 0) != nil {
				return ErrState
			}
			for _, name := range []string{"db-password", "divoid-pepper", "divoid-key", "instance", "private.json"} {
				path := filepath.Join(s.Dir, name)
				if _, e := os.Lstat(path); e == nil {
					if os.Lchown(path, 0, 0) != nil {
						return ErrState
					}
				}
			}
		}
	}
	state.Prepared = true
	if v.Processor.save(state) != nil {
		return ErrState
	}
	return v.Processor.prepareOwnership()
}

// privateState reads only the two root-only volumes; it never requires the application store.
func (v Stores) privateState() (privateSeed, error) {
	var state privateSeed
	b, e := v.DiVoid.read("private.json")
	if e != nil || json.Unmarshal(b, &state) != nil || state.Version != 1 || state.Instance == "" {
		return privateSeed{}, ErrState
	}
	instance, e := v.DiVoid.secret("instance")
	if e != nil || instance != state.Instance {
		return privateSeed{}, ErrState
	}
	key, e := v.DiVoid.secret("divoid-key")
	if e != nil || fingerprint([]byte(key)) != state.KeyHash {
		return privateSeed{}, ErrState
	}
	pepper, e := v.DiVoid.secret("divoid-pepper")
	if e != nil || fingerprint([]byte(pepper)) != state.PepperHash {
		return privateSeed{}, ErrState
	}
	password, e := v.Database.secret("db-password")
	if e != nil || fingerprint([]byte(password)) != state.PasswordHash {
		return privateSeed{}, ErrState
	}
	return state, nil
}
