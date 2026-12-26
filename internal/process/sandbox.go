package process

import (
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

// Check runs an empty step in the sandbox and remembers why a host cannot run one.
func (p *Python) Check(ctx context.Context) error {
	_, err := p.script(ctx, "", "traversal", map[string]any{})
	var failed *Error
	if !errors.As(err, &failed) || failed.Code != SandboxUnavailable {
		return nil
	}
	p.refusal = failure(SandboxUnavailable, "Python steps cannot run on this host: "+failed.cause)
	return p.refusal
}

// Admit refuses a Blueprint carrying Python source on a host whose Check failed.
func (p Python) Admit(b Blueprint) error {
	if p.refusal != nil && slices.ContainsFunc(b.Nodes, func(n DraftNode) bool { return carriesPython(n.Type) }) {
		return p.refusal
	}
	return nil
}

// AdmitLoaded refuses a loaded process carrying Python source on a host whose Check failed.
func (p Python) AdmitLoaded(s *Snapshot) error {
	if p.refusal == nil {
		return nil
	}
	for _, node := range s.Nodes {
		if carriesPython(node.Type) {
			return p.refusal
		}
	}
	return nil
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
