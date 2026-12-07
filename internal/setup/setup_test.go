package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/clockwork-iceland/payday-mcp/internal/config"
)

func fakePayday(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/token":
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			if body["clientId"] != "good-id" || body["clientSecret"] != "good-secret" {
				http.Error(w, `{"message":"invalid client"}`, http.StatusUnauthorized)
				return
			}
			w.Write([]byte(`{"accessToken":"tok"}`))
		case "/companies/me":
			w.Write([]byte(`{"name":"Example ehf."}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSetupVerifiesAndSavesPrivately(t *testing.T) {
	srv := fakePayday(t)
	path := filepath.Join(t.TempDir(), "cfg", "env")
	var out bytes.Buffer
	err := Run(context.Background(), strings.NewReader("good-id\ngood-secret\n"), &out,
		Options{Path: path, BaseURL: srv.URL, Executable: "/opt/payday-mcp"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	vals, err := config.ReadDotenv(path)
	if err != nil {
		t.Fatal(err)
	}
	if vals["PAYDAY_CLIENT_ID"] != "good-id" || vals["PAYDAY_CLIENT_SECRET"] != "good-secret" {
		t.Fatalf("saved %v", vals)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, want 0600", st.Mode().Perm())
	}
	if st, _ := os.Stat(filepath.Dir(path)); st.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v, want 0700", st.Mode().Perm())
	}
	s := out.String()
	for _, want := range []string{"Example ehf.", "claude mcp add payday --scope user -- /opt/payday-mcp"} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "good-secret") {
		t.Error("output echoes the secret")
	}
}

func TestSetupSavesNothingOnBadCredentials(t *testing.T) {
	srv := fakePayday(t)
	path := filepath.Join(t.TempDir(), "env")
	err := Run(context.Background(), strings.NewReader("good-id\nwrong\n"), &bytes.Buffer{},
		Options{Path: path, BaseURL: srv.URL})
	if err == nil {
		t.Fatal("expected an error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file written despite failure: %v", err)
	}
}

func TestSetupTestKeepsProductionCredentials(t *testing.T) {
	srv := fakePayday(t)
	path := filepath.Join(t.TempDir(), "env")
	os.WriteFile(path, []byte("PAYDAY_CLIENT_ID=prod\nPAYDAY_CLIENT_SECRET=prodsecret\nTEST_PAYDAY_CLIENT_ID=old\nPAYDAY_READ_ONLY=true\n"), 0o600)
	var out bytes.Buffer
	if err := Run(context.Background(), strings.NewReader("good-id\ngood-secret\n"), &out,
		Options{Test: true, Path: path, BaseURL: srv.URL, Executable: "/opt/payday-mcp"}); err != nil {
		t.Fatal(err)
	}
	vals, _ := config.ReadDotenv(path)
	want := map[string]string{"PAYDAY_CLIENT_ID": "prod", "PAYDAY_CLIENT_SECRET": "prodsecret",
		"TEST_PAYDAY_CLIENT_ID": "good-id", "TEST_PAYDAY_CLIENT_SECRET": "good-secret", "PAYDAY_READ_ONLY": "true"}
	for k, v := range want {
		if vals[k] != v {
			t.Errorf("%s = %q, want %q", k, vals[k], v)
		}
	}
	if !strings.Contains(out.String(), "claude mcp add payday-test --scope user -e PAYDAY_ENV=test -- /opt/payday-mcp") {
		t.Errorf("missing sandbox registration line:\n%s", out.String())
	}
}

func TestSetupRequiresBothValues(t *testing.T) {
	err := Run(context.Background(), strings.NewReader("\n\n"), &bytes.Buffer{},
		Options{Path: filepath.Join(t.TempDir(), "env"), BaseURL: "http://127.0.0.1:1"})
	if err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("got %v", err)
	}
}

func TestSetupPrintsLauncherCommand(t *testing.T) {
	srv := fakePayday(t)
	var out bytes.Buffer
	err := Run(context.Background(), strings.NewReader("good-id\ngood-secret\n"), &out, Options{
		Path: filepath.Join(t.TempDir(), "env"), BaseURL: srv.URL,
		Executable: "/home/x/.npm/_npx/abc/payday-mcp", Command: []string{"npx", "-y", "payday-mcp"}})
	if err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"claude mcp add payday --scope user -- npx -y payday-mcp",
		`"payday": { "command": "npx", "args": ["-y", "payday-mcp"] }`,
		"npx -y payday-mcp setup --test",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "_npx") {
		t.Errorf("output leaks the npx cache path:\n%s", s)
	}
}
