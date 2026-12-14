//go:build !linux && !darwin

package setup

import "os"

func tryLock(*os.File) error { return ErrState }
