package process

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// SandboxUnavailable is the code of anything that needs Python on a host where the sandbox does not start.
const SandboxUnavailable = "script_sandbox_unavailable"

const (
	// SandboxLandlock limits a script's files with Landlock; it is what an unset Python.Sandbox means.
	SandboxLandlock = "landlock"
	// SandboxSealed loads a fixed module list and then refuses every file operation.
	SandboxSealed = "sealed"
)

const (
	sandboxRefusedExit  = 78
	missingModuleExit   = 79
	missingEncodingExit = 80
	deepInputExit       = 81
	runtimeMissing      = "the Python runtime is not installed"
)

var loadedName = regexp.MustCompile(`^[A-Za-z0-9_.]{1,64}$`)

func (p Python) mode() string { return cmp.Or(p.Sandbox, SandboxLandlock) }

// Status is the sandbox mode in force, or "unavailable" where the start check failed.
func (p Python) Status() string {
	if p.startFailed {
		return "unavailable"
	}
	return p.mode()
}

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
	reason := cmp.Or(failed.cause, failed.Message)
	if strings.Contains(reason, "Landlock") {
		reason += "; PROCESSOR_SCRIPT_SANDBOX=" + SandboxSealed + " runs without it"
	}
	return failure(SandboxUnavailable, "Python steps cannot run on this host: "+reason)
}

func carriesPython(nodeType string) bool {
	return nodeType == "process-step-code" || nodeType == toolCodeType
}

func unstartable(cause string) *Error {
	refusal := failure(SandboxUnavailable, "isolated Python runtime unavailable")
	refusal.cause = cause
	return refusal
}

func notLoaded(err error, diagnostic string) (*Error, bool) {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return nil, false
	}
	name := diagnostic[strings.LastIndexByte(diagnostic, '\n')+1:]
	if !loadedName.MatchString(name) {
		return nil, false
	}
	switch exit.ExitCode() {
	case missingModuleExit:
		return failure("script_module_unavailable", "the "+SandboxSealed+" sandbox offers no module "+name), true
	case missingEncodingExit:
		return failure("script_encoding_unavailable", "the "+SandboxSealed+" sandbox offers no encoding "+name), true
	}
	return nil, false
}

func inputTooDeep(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == deepInputExit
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
