package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pdfID = "11111111-1111-4111-8111-111111111111"

func TestDownloadPDFWritesPrivateFileInPDFDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pdfs")
	fake := &fakePayday{routes: map[string]string{"GET /invoices/" + pdfID + "/pdf": "%PDF-1.4 fake"}}
	cs := connect(t, fake, Options{PDFDir: dir})

	out, isErr := callTool(t, cs, "payday_download_invoice_pdf", map[string]any{"id": pdfID})
	if isErr {
		t.Fatalf("unexpected error: %s", out)
	}
	want := filepath.Join(dir, "invoice-"+pdfID+".pdf")
	if !strings.Contains(out, want) {
		t.Fatalf("result %q does not name %s", out, want)
	}
	st, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", st.Mode().Perm())
	}
	if dst, _ := os.Stat(dir); dst.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, want 0700", dst.Mode().Perm())
	}
}

func TestDownloadPDFRejectsCallerPath(t *testing.T) {
	target := filepath.Join(t.TempDir(), "victim")
	fake := &fakePayday{routes: map[string]string{"GET /invoices/" + pdfID + "/pdf": "%PDF"}}
	cs := connect(t, fake, Options{PDFDir: t.TempDir()})

	_, isErr := callTool(t, cs, "payday_download_invoice_pdf", map[string]any{"id": pdfID, "path": target})
	if !isErr {
		t.Fatal("expected a caller-supplied path to be rejected")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("file was written to caller path: %v", err)
	}
}

func TestDownloadPDFRejectsNonGUID(t *testing.T) {
	fake := &fakePayday{routes: map[string]string{}}
	cs := connect(t, fake, Options{PDFDir: t.TempDir()})

	for _, id := range []string{"../../etc/passwd", "abc", pdfID + "/../x"} {
		if _, isErr := callTool(t, cs, "payday_download_invoice_pdf", map[string]any{"id": id}); !isErr {
			t.Errorf("id %q accepted", id)
		}
	}
	if n := len(fake.calls); n != 0 {
		t.Errorf("%d API calls made for invalid ids", n)
	}
}

func TestDownloadPDFDoesNotFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "invoice-"+pdfID+".pdf")); err != nil {
		t.Fatal(err)
	}
	fake := &fakePayday{routes: map[string]string{"GET /invoices/" + pdfID + "/pdf": "%PDF new"}}
	cs := connect(t, fake, Options{PDFDir: dir})

	if out, isErr := callTool(t, cs, "payday_download_invoice_pdf", map[string]any{"id": pdfID}); isErr {
		t.Fatalf("unexpected error: %s", out)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("symlink target was overwritten: %q", b)
	}
}
