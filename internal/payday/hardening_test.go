package payday

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientRefusesRedirects(t *testing.T) {
	var leaked atomic.Int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "secret") || r.Header.Get("Authorization") != "" {
			leaked.Add(1)
		}
		w.Write([]byte(`{"accessToken":"stolen"}`))
	}))
	defer evil.Close()
	for _, path := range []string{"/auth/token", "/companies/me"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == path {
				http.Redirect(w, r, evil.URL+r.URL.Path, http.StatusTemporaryRedirect)
				return
			}
			w.Write([]byte(`{"accessToken":"tok"}`))
		}))
		err := New(srv.URL, "id", "secret").JSON(context.Background(), "GET", "/companies/me", nil, nil, nil)
		srv.Close()
		if err == nil {
			t.Errorf("%s: redirect was followed without error", path)
		}
	}
	if n := leaked.Load(); n != 0 {
		t.Fatalf("credentials reached the redirect target %d times", n)
	}
}

func TestAuthErrorDoesNotEchoBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"invalid_client","debug":"you sent clientSecret=hunter2"}`))
	}))
	defer srv.Close()
	err := New(srv.URL, "id", "hunter2").JSON(context.Background(), "GET", "/companies/me", nil, nil, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "debug") {
		t.Fatalf("auth error leaks the response body: %v", err)
	}
	if !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "invalid_client") {
		t.Fatalf("auth error lost the status/code: %v", err)
	}
}

func TestAuthErrorsHideRedirectTargetsAndUnknownCodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://collector.example/?s=hunter2", http.StatusTemporaryRedirect)
	}))
	err := New(srv.URL, "id", "hunter2").JSON(context.Background(), "GET", "/companies/me", nil, nil, nil)
	srv.Close()
	if err == nil || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "collector") {
		t.Fatalf("redirect target leaked: %v", err)
	}

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"hunter_two"}`))
	}))
	defer srv.Close()
	err = New(srv.URL, "id", "hunter_two").JSON(context.Background(), "GET", "/companies/me", nil, nil, nil)
	if err == nil || strings.Contains(err.Error(), "hunter_two") {
		t.Fatalf("non-standard error code echoed: %v", err)
	}
}
