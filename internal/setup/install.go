package setup

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// BinaryName is the executable's file name on this OS.
func BinaryName() string {
	if runtime.GOOS == "windows" {
		return "payday-mcp.exe"
	}
	return "payday-mcp"
}

// Install copies the executable at src into dir (created 0700) and returns the
// installed path. The copy is written to a temp file and renamed into place,
// so it replaces an older version atomically and never follows a symlink at
// the destination.
//
// This exists because `npx -y payday-mcp` prefers a payday-mcp provided by the
// project in the current directory. MCP clients start servers inside whatever
// project is open, so registering the npx command would let a malicious
// repository run its own "payday-mcp" with the user's credentials. Registering
// an absolute path to this copy avoids that.
func Install(src, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, BinaryName())
	if same(src, dst) {
		return dst, nil
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, ".install-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Chmod(0o700); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", fmt.Errorf("replacing %s (if the server is running, stop your AI client and retry): %w", dst, err)
	}
	return dst, nil
}

func same(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}
