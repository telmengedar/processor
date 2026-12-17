//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

type custodyInput struct {
	reads     int
	protected bool
}

func (r *custodyInput) Read([]byte) (int, error) {
	r.reads++
	v, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, 3, 0, 0, 0, 0, 0)
	var limit syscall.Rlimit
	r.protected = e == 0 && v == 0 && syscall.Getrlimit(syscall.RLIMIT_CORE, &limit) == nil && limit.Cur == 0 && limit.Max == 0
	return 0, io.EOF
}

func TestPublisherDumpGuardBeforeInput(t *testing.T) {
	for _, scenario := range []string{"core", "set", "get", "nonzero"} {
		t.Run(scenario, func(t *testing.T) {
			sentinel := errors.New("PRIVATE_CONFIG_ERROR")
			calls := []string{}
			guard := func() error {
				return verifyDumpProtection(dumpCalls{
					core: func() error {
						calls = append(calls, "core")
						if scenario == "core" {
							return sentinel
						}
						return nil
					},
					set: func() error {
						calls = append(calls, "set")
						if scenario == "set" {
							return sentinel
						}
						return nil
					},
					get: func() (uintptr, error) {
						calls = append(calls, "get")
						if scenario == "get" {
							return 0, sentinel
						}
						if scenario == "nonzero" {
							return 1, nil
						}
						return 0, nil
					},
				})
			}
			input := &custodyInput{}
			var out, diag bytes.Buffer
			dials := 0
			code := runWithGuard([]string{"PRIVATE_ARG"}, input, &out, &diag, func() (process.FeedbackPublisher, error) { dials++; return nil, sentinel }, guard)
			expected := "core,set,get"
			if scenario == "core" {
				expected = "core"
			}
			if scenario == "set" {
				expected = "core,set"
			}
			if strings.Join(calls, ",") != expected {
				t.Fatalf("scenario not reached: %v", calls)
			}
			var r receipt
			if json.Unmarshal(out.Bytes(), &r) != nil || code != 1 || r.Stage != "startup" || r.Cause != "dump_protection_unavailable" || len(r.CreatedNodes) != 0 || r.UncertainAllocation || input.reads != 0 || dials != 0 || diag.Len() != 0 || strings.Contains(out.String(), "PRIVATE_") {
				t.Fatal("guard failure admitted input/config or leaked detail")
			}
		})
	}
}

func TestPublisherCommandProtectsBeforeRead(t *testing.T) {
	if os.Getenv("PROCESSOR_SYNTHETIC_PUBLISHER_CHILD") == "1" {
		v, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, 3, 0, 0, 0, 0, 0)
		if e != 0 || v != 1 {
			t.Fatal("exec control not dumpable")
		}
		input := &custodyInput{}
		var out, diag bytes.Buffer
		dials := 0
		code := run([]string{"-mode", "publish", "-memory-root", "100", "-memory-root-sha256", strings.Repeat("0", 64)}, input, &out, &diag, func() (process.FeedbackPublisher, error) { dials++; return nil, errors.New("PRIVATE_CONFIG") })
		if input.reads == 0 || !input.protected {
			t.Fatal("actual publisher input read without protection")
		}
		if code != 1 || dials != 0 || diag.Len() != 0 || strings.Contains(out.String(), "PRIVATE_") {
			t.Fatal("unsafe synthetic receipt")
		}
		raw, _ := json.Marshal(blueprint())
		out.Reset()
		code = run([]string{"-mode", "check-pin", "-memory-root", "100", "-memory-root-sha256", process.Hash("{}")}, bytes.NewReader(raw), &out, &diag, func() (process.FeedbackPublisher, error) {
			dials++
			probe := &custodyInput{}
			probe.Read(nil)
			if !probe.protected {
				t.Fatal("configuration consumer without protection")
			}
			return newGraph(), nil
		})
		if code != 0 || dials != 1 {
			t.Fatal("configuration consumer not reached")
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPublisherCommandProtectsBeforeRead$")
	cmd.Env = append(os.Environ(), "PROCESSOR_SYNTHETIC_PUBLISHER_CHILD=1")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("publisher kernel guard: %v %s", err, raw)
	}
}
