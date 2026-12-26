package process

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"slices"
	"strings"
)

// SandboxUnavailable is the code of anything that needs Python on a host where the sandbox does not start.
const SandboxUnavailable = "script_sandbox_unavailable"

const (
	sandboxRefusedExit = 78
	runtimeMissing     = "the Python runtime is not installed"
)

// Check runs an empty step in the sandbox and remembers a failure, so that admission asks the host again.
func (p *Python) Check(ctx context.Context) error {
	err := p.probe(ctx)
	p.startFailed = err != nil
	return err
}

// Admit refuses a Blueprint carrying Python source where the start check failed and the sandbox still does not run.
func (p Python) Admit(ctx context.Context, b Blueprint) error {
	if p.startFailed && slices.ContainsFunc(b.Nodes, func(n DraftNode) bool { return carriesPython(n.Type) }) {
		return p.probe(ctx)
	}
	return nil
}

// AdmitLoaded is Admit for a loaded process.
func (p Python) AdmitLoaded(ctx context.Context, s *Snapshot) error {
	if !p.startFailed {
		return nil
	}
	for _, node := range s.Nodes {
		if carriesPython(node.Type) {
			return p.probe(ctx)
		}
	}
	return nil
}

func (p Python) probe(ctx context.Context) error {
	_, err := p.script(ctx, "", "traversal", map[string]any{})
	if err == nil {
		return nil
	}
	failed := asError(err, SandboxUnavailable)
	return failure(SandboxUnavailable, "Python steps cannot run on this host: "+cmp.Or(failed.cause, failed.Message))
}

func carriesPython(nodeType string) bool {
	return nodeType == "process-step-code" || nodeType == toolCodeType
}

func unstartable(cause string) *Error {
	refusal := failure(SandboxUnavailable, "isolated Python runtime unavailable")
	refusal.cause = cause
	return refusal
}

func startFailure(err error, diagnostic string) string {
	var exit *exec.ExitError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return runtimeMissing
	case errors.As(err, &exit) && exit.ExitCode() == sandboxRefusedExit && diagnostic != "":
		return strings.TrimSpace(diagnostic)
	default:
		return "the interpreter did not start"
	}
}
