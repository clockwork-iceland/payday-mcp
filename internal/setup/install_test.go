package setup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstallCopiesPrivatelyAndReplaces(t *testing.T) {
	src := filepath.Join(t.TempDir(), "payday-mcp-src")
	os.WriteFile(src, []byte("v1"), 0o755)
	dir := filepath.Join(t.TempDir(), "bin")

	dst, err := Install(src, dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "v1" {
		t.Fatalf("installed %q", b)
	}
	if st, _ := os.Stat(dst); st.Mode().Perm() != 0o700 {
		t.Errorf("binary mode %v, want 0700", st.Mode().Perm())
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v, want 0700", st.Mode().Perm())
	}

	os.WriteFile(src, []byte("v2"), 0o755)
	if _, err := Install(src, dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "v2" {
		t.Fatalf("update not applied: %q", b)
	}
	// Installing from the installed copy itself is a no-op, not a truncation.
	if _, err := Install(dst, dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "v2" {
		t.Fatalf("self-install damaged the binary: %q", b)
	}
}

func TestInstallReplacesSymlinkInsteadOfFollowing(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	os.WriteFile(src, []byte("new"), 0o755)
	victim := filepath.Join(t.TempDir(), "victim")
	os.WriteFile(victim, []byte("keep"), 0o600)
	dir := t.TempDir()
	os.Symlink(victim, filepath.Join(dir, BinaryName()))

	if _, err := Install(src, dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("symlink target overwritten: %q", b)
	}
}

func TestInstallReplacesSymlinkToSource(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	os.WriteFile(src, []byte("bin"), 0o755)
	dir := t.TempDir()
	dst := filepath.Join(dir, BinaryName())
	os.Symlink(src, dst)

	if _, err := Install(src, dir); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(dst); !st.Mode().IsRegular() {
		t.Fatal("destination is still a symlink to the source")
	}
}

func TestInstallRefusesSharedDirectory(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	os.WriteFile(src, []byte("bin"), 0o755)
	dir := filepath.Join(t.TempDir(), "shared")
	os.Mkdir(dir, 0o777)
	os.Chmod(dir, 0o777)
	if _, err := Install(src, dir); err == nil {
		t.Fatal("installed into a world-writable directory")
	}
}
