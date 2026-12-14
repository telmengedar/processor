// Package setup implements the explicitly selected portable setup modes.
package setup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

var secretNames = []string{"divoid-key", "workflow-token"}
var secretInputs = map[string]string{"divoid-key": "PROCESSOR_DIVOID_KEY", "workflow-token": "PROCESSOR_WORKFLOW_TOKEN"}

func (s Store) checkSupplied() error {
	for _, key := range secretInputs {
		if _, _, e := resolveSecret(key); e != nil {
			return e
		}
	}
	return nil
}

func newSecret() string { return rand.Text() + rand.Text() }

func fingerprint(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

var ErrState = errors.New("setup state unavailable or conflicting; restore the matching private state and database")
var ErrBusy = errors.New("setup busy; another initializer holds the private store")
var ErrUpstream = errors.New("qualified DiVoid bootstrap contract is not installed")

// State contains only nonsecret committed identities. Credentials live in separate private files.
type State struct {
	Prepared     bool              `json:"prepared"`
	Version      int               `json:"version"`
	Instance     string            `json:"instance"`
	Principal    int64             `json:"principal"`
	RootName     string            `json:"rootName,omitempty"`
	RootType     string            `json:"rootType,omitempty"`
	Root         int64             `json:"root"`
	GraphURL     string            `json:"graphUrl"`
	Build        string            `json:"build"`
	Fingerprints map[string]string `json:"fingerprints"`
}

type Store struct{ Dir string }

func (s Store) read(name string) ([]byte, error) {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, ErrState
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, ErrState
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, ErrState
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, ErrState
	}
	b, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(b) > 8192 {
		return nil, ErrState
	}
	return b, nil
}

// write atomically commits one private file and synchronizes its parent directory.
func (s Store) write(name string, b []byte) error {
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return ErrState
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return ErrState
	}
	defer root.Close()
	tmp := ".pending-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return ErrState
	}
	defer root.Remove(tmp)
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return ErrState
	}
	if err = root.Rename(tmp, name); err != nil {
		return ErrState
	}
	dir, err := root.Open(".")
	if err != nil {
		return ErrState
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return ErrState
	}
	return nil
}

func (s Store) secret(name string) (string, error) {
	b, err := s.read(name)
	if err != nil || len(b) == 0 {
		return "", ErrState
	}
	return string(b), nil
}
func (s Store) load() (State, error) {
	var state State
	b, err := s.read("manifest.json")
	if err != nil {
		return state, ErrState
	}
	if json.Unmarshal(b, &state) != nil || state.Version != 1 || state.Instance == "" {
		return State{}, ErrState
	}
	seed, e := s.read("instance")
	if e != nil || string(seed) != state.Instance {
		return State{}, ErrState
	}
	for _, name := range secretNames {
		b, e := s.read(name)
		if e != nil || state.Fingerprints[name] != fingerprint(b) {
			return State{}, ErrState
		}
	}
	return state, nil
}
func (s Store) save(state State) error {
	b, err := json.Marshal(state)
	if err != nil {
		return ErrState
	}
	return s.write("manifest.json", b)
}

func (s Store) lock(ctx context.Context) (func(), error) {
	info, err := os.Lstat(s.Dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, ErrState
	}
	lockPath := filepath.Join(s.Dir, ".lock")
	if info, e := os.Lstat(lockPath); e == nil && (!info.Mode().IsRegular() || info.Mode().Perm() != 0600) {
		return nil, ErrState
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, ErrState
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		if tryLock(f) == nil {
			return func() { f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ErrBusy
		case <-deadline.C:
			f.Close()
			return nil, ErrBusy
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Prepare initializes only the canonical application store. Full portable preparation uses Stores.Prepare.
func (s Store) Prepare(ctx context.Context, build, binDir string) error {
	if e := ensureDirectory(s.Dir); e != nil {
		return e
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	return s.prepareLocked(build, binDir)
}
func ensureDirectory(path string) error {
	if os.MkdirAll(path, 0700) != nil {
		return ErrState
	}
	info, e := os.Lstat(path)
	if e != nil || !info.IsDir() {
		return ErrState
	}
	if info.Mode().Perm() != 0700 {
		entries, e := os.ReadDir(path)
		if e != nil || len(entries) != 0 {
			return ErrState
		}
		if os.Chmod(path, 0700) != nil {
			return ErrState
		}
	}
	return nil
}
func (s Store) prepareLocked(build, binDir string) error {
	stateBytes, readErr := s.read("manifest.json")
	if readErr == nil {
		_ = stateBytes
		if _, e := s.load(); e != nil {
			return e
		}
		if s.checkSupplied() != nil {
			return ErrState
		}
		for _, name := range []string{"divoid-key", "workflow-token"} {
			if _, err := s.secret(name); err != nil {
				return err
			}
		}
		if e := s.copyBinary(binDir); e != nil {
			return e
		}
		return s.prepareOwnership()
	}
	if !errors.Is(readErr, os.ErrNotExist) {
		return ErrState
	}
	// The durable seed precedes all external writes. It also distinguishes a new volume from incomplete recovery.
	var seed string
	b, err := s.read("instance")
	if err == nil {
		seed = string(b)
		if seed == "" {
			return ErrState
		}
	} else if errors.Is(err, os.ErrNotExist) {
		entries, e := os.ReadDir(s.Dir)
		if e != nil {
			return ErrState
		}
		for _, entry := range entries {
			if entry.Name() != ".lock" {
				return ErrState
			}
		}
		seed = rand.Text()
		if s.write("instance", []byte(seed)) != nil {
			return ErrState
		}
	} else {
		return ErrState
	}
	for _, name := range []string{"divoid-key", "workflow-token"} {
		b, e := s.read(name)
		if e == nil {
			if len(b) == 0 {
				return ErrState
			}
			continue
		}
		if !errors.Is(e, os.ErrNotExist) {
			return ErrState
		}
		value, present, e := resolveSecret(secretInputs[name])
		if e != nil {
			return ErrState
		}
		if !present {
			value = newSecret()
		}
		if s.write(name, []byte(value)) != nil {
			return ErrState
		}
	}
	fingerprints := map[string]string{}
	for _, name := range secretNames {
		b, e := s.read(name)
		if e != nil {
			return ErrState
		}
		fingerprints[name] = fingerprint(b)
	}
	if s.save(State{Version: 1, Instance: seed, Build: build, Fingerprints: fingerprints}) != nil {
		return ErrState
	}
	if e := s.copyBinary(binDir); e != nil {
		return e
	}
	return s.prepareOwnership()
}
func (s Store) copyBinary(dir string) error {
	if dir == "" {
		return nil
	}
	if os.MkdirAll(dir, 0755) != nil {
		return ErrState
	}
	path, err := os.Executable()
	if err != nil {
		return ErrState
	}
	src, err := os.Open(path)
	if err != nil {
		return ErrState
	}
	defer src.Close()
	f, err := os.CreateTemp(dir, ".processor-pending-")
	if err != nil {
		return ErrState
	}
	defer os.Remove(f.Name())
	if f.Chmod(0755) != nil {
		f.Close()
		return ErrState
	}
	sourceHash := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, sourceHash), src)
	if err == nil {
		err = f.Sync()
	}
	f.Close()
	if err != nil {
		return ErrState
	}
	verify, e := os.Open(f.Name())
	if e != nil {
		return ErrState
	}
	copiedHash := sha256.New()
	_, e = io.Copy(copiedHash, verify)
	verify.Close()
	if e != nil || hex.EncodeToString(copiedHash.Sum(nil)) != hex.EncodeToString(sourceHash.Sum(nil)) {
		return ErrState
	}
	if os.Rename(f.Name(), filepath.Join(dir, "processor")) != nil {
		return ErrState
	}
	d, err := os.Open(dir)
	if err != nil {
		return ErrState
	}
	defer d.Close()
	if d.Sync() != nil {
		return ErrState
	}
	return nil
}

func (s Store) prepareOwnership() error {
	if os.Geteuid() != 0 {
		return nil
	}
	for _, name := range []string{"instance", "divoid-key", "workflow-token", "manifest.json", "root-intent", ".lock"} {
		path := filepath.Join(s.Dir, name)
		if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
			continue
		} else if e != nil {
			return ErrState
		}
		if os.Lchown(path, 65532, 65532) != nil {
			return ErrState
		}
	}
	if os.Chown(s.Dir, 65532, 65532) != nil {
		return ErrState
	}
	return nil
}
