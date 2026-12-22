//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

type unreadPrivateInput struct{ reads int }

func (r *unreadPrivateInput) Read([]byte) (int, error) {
	r.reads++
	return 0, errors.New("PRIVATE_INPUT")
}

func TestPrivateDumpGuardBeforeInput(t *testing.T) {
	for _, mode := range []string{"core", "set", "get", "nonzero"} {
		t.Run(mode, func(t *testing.T) {
			input := &unreadPrivateInput{}
			var out bytes.Buffer
			guard := func() error {
				return verifyDumpProtection(dumpCalls{
					core: func() error {
						if mode == "core" {
							return errors.New("PRIVATE_CONFIG")
						}
						return nil
					},
					set: func() error {
						if mode == "set" {
							return errors.New("PRIVATE_SET")
						}
						return nil
					},
					get: func() (uintptr, error) {
						if mode == "get" {
							return 0, errors.New("PRIVATE_GET")
						}
						if mode == "nonzero" {
							return 1, nil
						}
						return 0, nil
					},
				})
			}
			if commandWithGuard(context.Background(), nil, input, &out, guard) != 1 || input.reads != 0 {
				t.Fatal("guard admitted input")
			}
			if !strings.Contains(out.String(), `"nativeErrorCode":"dump_protection_unavailable"`) || !strings.Contains(out.String(), `"hold":true`) {
				t.Fatalf("unsafe receipt: %s", out.String())
			}
			if strings.Contains(out.String(), "PRIVATE_") {
				t.Fatal("leaked guard detail")
			}
		})
	}
}

func TestPrivateDumpFailureReceiptNoLeak(t *testing.T) {
	var out bytes.Buffer
	input := &unreadPrivateInput{}
	if commandWithGuard(context.Background(), []string{"PRIVATE_ARG"}, input, &out, func() error { return errors.New("PRIVATE_CONFIG_ERROR") }) != 1 || input.reads != 0 || strings.Contains(out.String(), "PRIVATE_") {
		t.Fatal("unsafe guard failure")
	}
}
