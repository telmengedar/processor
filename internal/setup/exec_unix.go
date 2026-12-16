//go:build linux || darwin

package setup

import (
	"os/exec"
	"syscall"
)

func execDiVoid(environment []string) error {
	path, e := exec.LookPath("dotnet")
	if e != nil {
		return ErrState
	}
	return syscall.Exec(path, []string{"dotnet", "Backend.dll"}, environment)
}
