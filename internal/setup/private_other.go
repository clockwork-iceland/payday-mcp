//go:build !unix

package setup

// checkPrivateDir is a no-op where Unix ownership and mode bits don't apply;
// on Windows the per-user profile folders are already private by default.
func checkPrivateDir(string) error { return nil }
