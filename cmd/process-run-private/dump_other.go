//go:build !linux

package main

import "errors"

func protectPrivateProcess() error { return errors.New("dump protection unavailable") }
