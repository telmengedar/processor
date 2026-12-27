package boot

import (
	"fmt"

	"github.com/telmengedar/processor/internal/process"
)

const envScriptSandbox = "PROCESSOR_SCRIPT_SANDBOX"

// LoadScriptSandbox reads the sandbox of Python steps and tools; unset means landlock, any other value is a startup error.
func LoadScriptSandbox() (string, error) {
	return loadScriptSandbox(lookupEnv)
}

func loadScriptSandbox(lookup lookupFunc) (string, error) {
	mode, present := lookup(envScriptSandbox)
	if !present {
		return process.SandboxLandlock, nil
	}
	if mode != process.SandboxLandlock && mode != process.SandboxSealed {
		return "", fmt.Errorf("%s is %q, want %s or %s, or leave it unset for %s", envScriptSandbox, mode, process.SandboxLandlock, process.SandboxSealed, process.SandboxLandlock)
	}
	return mode, nil
}
