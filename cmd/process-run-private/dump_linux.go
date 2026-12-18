//go:build linux

package main

import (
	"errors"
	"syscall"
)

var errDumpProtection = errors.New("dump protection unavailable")

type dumpCalls struct {
	core func() error
	set  func() error
	get  func() (uintptr, error)
}

func verifyDumpProtection(c dumpCalls) error {
	if c.core() != nil || c.set() != nil {
		return errDumpProtection
	}
	value, err := c.get()
	if err != nil || value != 0 {
		return errDumpProtection
	}
	return nil
}

func protectPrivateProcess() error {
	return verifyDumpProtection(dumpCalls{
		core: func() error {
			if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{}); err != nil {
				return err
			}
			var limit syscall.Rlimit
			if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &limit); err != nil {
				return err
			}
			if limit.Cur != 0 || limit.Max != 0 {
				return errDumpProtection
			}
			return nil
		},
		set: func() error {
			_, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, 4, 0, 0, 0, 0, 0)
			if e != 0 {
				return e
			}
			return nil
		},
		get: func() (uintptr, error) {
			v, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, 3, 0, 0, 0, 0, 0)
			if e != 0 {
				return v, e
			}
			return v, nil
		},
	})
}
