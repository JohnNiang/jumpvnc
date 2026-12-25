//go:build !linux && !windows

package main

import "runtime"

func newUnlockPasswordStore() passwordStore {
	if runtime.GOOS == "darwin" {
		return newPasswordStore()
	}
	return nil
}
