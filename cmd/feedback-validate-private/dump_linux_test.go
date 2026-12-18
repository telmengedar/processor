//go:build linux

package main

import (
	"errors"
	"testing"
)

func TestProtectionFailures(t *testing.T) {
	for _, which := range []string{"core", "set", "get", "nonzero"} {
		t.Run(which, func(t *testing.T) {
			calls := dumpCalls{core: func() error { return nil }, set: func() error { return nil }, get: func() (uintptr, error) { return 0, nil }}
			switch which {
			case "core":
				calls.core = func() error { return errors.New("synthetic") }
			case "set":
				calls.set = func() error { return errors.New("synthetic") }
			case "get":
				calls.get = func() (uintptr, error) { return 0, errors.New("synthetic") }
			case "nonzero":
				calls.get = func() (uintptr, error) { return 1, nil }
			}
			if verifyDumpProtection(calls) == nil {
				t.Fatal("guard accepted failed protection")
			}
		})
	}
}
