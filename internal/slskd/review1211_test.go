package slskd

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A failed entry plus an unreadable transfer record is an unknown state, not a refusal.
func TestDownloadLookupErrorIsNotRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"enqueued":[],"failed":[{}]}`))
			return
		}
		w.WriteHeader(500)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()
	err := New(srv.URL, "k").Download(context.Background(), "u", `a\b.flac`, 1)
	if err == nil || errors.Is(err, ErrNotEnqueued) {
		t.Fatalf("want a lookup error that is not ErrNotEnqueued, got %v", err)
	}
	// Connection dropped mid-lookup: unreachable, which Start does not blame on the user.
	n := 0
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n++; n == 1 {
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"enqueued":[],"failed":[{}]}`))
			return
		}
		hj, _ := w.(http.Hijacker)
		c, _, _ := hj.Hijack()
		c.Close()
	}))
	defer srv2.Close()
	err = New(srv2.URL, "k").Download(context.Background(), "u", `a\b.flac`, 1)
	if !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrNotEnqueued) {
		t.Fatalf("want ErrUnreachable, got %v", err)
	}
}
