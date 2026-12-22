//go:build linux && integration

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

func TestPrivateDumpGuardKernelState(t *testing.T) {
	if os.Getenv("PROCESSOR_SYNTHETIC_DUMP_CHILD") == "1" {
		if protectPrivateProcess() != nil {
			os.Exit(90)
		}
		v, _, err := syscall.RawSyscall6(syscall.SYS_PRCTL, 3, 0, 0, 0, 0, 0)
		var limit syscall.Rlimit
		if err != 0 || v != 0 || syscall.Getrlimit(syscall.RLIMIT_CORE, &limit) != nil || limit.Cur != 0 || limit.Max != 0 {
			os.Exit(91)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPrivateDumpGuardKernelState$")
	cmd.Env = append(os.Environ(), "PROCESSOR_SYNTHETIC_DUMP_CHILD=1")
	if err := cmd.Run(); err != nil {
		t.Fatalf("kernel guard subprocess: %v", err)
	}
}

type protectedPrivateInput struct {
	read      bool
	protected bool
}

func (r *protectedPrivateInput) Read([]byte) (int, error) {
	r.read = true
	v, _, err := syscall.RawSyscall6(syscall.SYS_PRCTL, 3, 0, 0, 0, 0, 0)
	var limit syscall.Rlimit
	r.protected = err == 0 && v == 0 && syscall.Getrlimit(syscall.RLIMIT_CORE, &limit) == nil && limit.Cur == 0 && limit.Max == 0
	return 0, io.EOF
}

func TestPrivateCommandProtectsBeforeRead(t *testing.T) {
	if os.Getenv("PROCESSOR_SYNTHETIC_COMMAND_CHILD") == "1" {
		v, _, err := syscall.RawSyscall6(syscall.SYS_PRCTL, 3, 0, 0, 0, 0, 0)
		if err != 0 || v != 1 {
			t.Fatal("exec control not dumpable")
		}
		input := &protectedPrivateInput{}
		var out bytes.Buffer
		args := []string{"--process-id", "1", "--memory-root-id", "2", "--process-sha256", strings.Repeat("0", 64), "--memory-root-sha256", strings.Repeat("0", 64), "--deadline", "1s", "--max-model-calls", "1", "--invocation-id", strings.Repeat("0", 32)}
		command(context.Background(), args, input, &out)
		if !input.read || !input.protected {
			t.Fatal("actual command input read without protection")
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPrivateCommandProtectsBeforeRead$")
	cmd.Env = append(os.Environ(), "PROCESSOR_SYNTHETIC_COMMAND_CHILD=1")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("command protection: %v %s", err, raw)
	}
}
