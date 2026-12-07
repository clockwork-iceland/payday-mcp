//go:build !unix

package tools

import (
	"errors"
	"os"
)

// lockWorkflow fails closed where flock and Unix permission checks are
// unavailable: the guarded workflow's at-most-once fence depends on both.
func lockWorkflow(*os.File) (func(), error) {
	return nil, errors.New("the guarded invoice workflow is only supported on Linux and macOS")
}
