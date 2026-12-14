//go:build !linux && !darwin

package setup

func execDiVoid([]string) error { return ErrState }
