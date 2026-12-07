//go:build unix

package tools

import (
	"errors"
	"os"
	"syscall"
)

// lockWorkflow takes a non-blocking exclusive flock on the workflow lock file.
func lockWorkflow(f *os.File) (unlock func(), err error) {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.New("workflow busy; retry same request ID")
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }, nil
}
