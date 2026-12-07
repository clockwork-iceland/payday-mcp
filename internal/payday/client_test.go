package payday

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientCachesTokenAndSendsHeaders(t *testing.T) {
	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Api-Version") != "alpha" || r.Header.Get("User-Agent") == "" {
			t.Errorf("missing required headers: %v", r.Header)
		}
		switch r.URL.Path {
		case "/auth/token":
			tokenCalls.Add(1)
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			if body["clientId"] != "id" || body["clientSecret"] != "secret" {
				t.Errorf("bad credentials payload: %v", body)
			}
			w.Write([]byte(`{"accessToken":"tok"}`))
		case "/companies/me":
			if r.Header.Get("Authorization") != "Bearer tok" {
				t.Errorf("bad auth header %q", r.Header.Get("Authorization"))
			}
			w.Write([]byte(`{"name":"Example ehf."}`))
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "id", "secret")
	for i := 0; i < 3; i++ {
		var out struct{ Name string }
		if err := c.JSON(context.Background(), "GET", "/companies/me", nil, nil, &out); err != nil {
			t.Fatal(err)
		}
		if out.Name != "Example ehf." {
			t.Fatalf("got %q", out.Name)
		}
	}
	if n := tokenCalls.Load(); n != 1 {
		t.Fatalf("token fetched %d times, want 1", n)
	}
}

func TestClientRefreshesTokenOn401(t *testing.T) {
	var tokenCalls, apiCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			tokenCalls.Add(1)
			w.Write([]byte(`{"accessToken":"tok"}`))
			return
		}
		if apiCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	if _, err := New(srv.URL, "id", "secret").Do(context.Background(), "GET", "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if tokenCalls.Load() != 2 || apiCalls.Load() != 2 {
		t.Fatalf("token calls %d, api calls %d; want 2 and 2", tokenCalls.Load(), apiCalls.Load())
	}
}

func TestClientReturnsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			w.Write([]byte(`{"accessToken":"tok"}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`Invalid input`))
	}))
	defer srv.Close()

	_, err := New(srv.URL, "id", "secret").Do(context.Background(), "POST", "/invoices", nil, map[string]any{})
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.Status != 400 || !strings.Contains(err.Error(), "Invalid input") {
		t.Fatalf("got %v", err)
	}
}
