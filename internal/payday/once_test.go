package payday

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// Mock HTTP contract: no production credentials, endpoints or invoice writes.
func TestJSONOnceNeverReplaysWrites(t *testing.T) {
	for _, status := range []int{401, 429, 500, 307, 308} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var writes, redirects atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/auth/token" {
					w.Write([]byte(`{"accessToken":"mock"}`))
					return
				}
				if r.URL.Path == "/redirect" {
					redirects.Add(1)
					w.Write([]byte(`{"id":"unexpected"}`))
					return
				}
				writes.Add(1)
				w.Header().Set("Location", "/redirect")
				w.WriteHeader(status)
			}))
			defer srv.Close()
			c := New(srv.URL, "mock", "mock")
			var out map[string]any
			if e := c.JSONOnce(context.Background(), "POST", "/invoices", nil, map[string]any{"sendEmail": true}, &out); e == nil {
				t.Fatal("expected error")
			}
			if writes.Load() != 1 || redirects.Load() != 0 {
				t.Fatalf("write=%d redirected=%d", writes.Load(), redirects.Load())
			}
		})
	}
}
func TestJSONOnceConnectionLossIsNotRetried(t *testing.T) {
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			w.Write([]byte(`{"accessToken":"mock"}`))
			return
		}
		writes.Add(1)
		conn, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		conn.Close()
	}))
	defer srv.Close()
	var out any
	if e := New(srv.URL, "mock", "mock").JSONOnce(context.Background(), "POST", "/invoices", nil, map[string]any{}, &out); e == nil {
		t.Fatal("connection loss accepted")
	}
	if writes.Load() != 1 {
		t.Fatal("write repeated", writes.Load())
	}
}
