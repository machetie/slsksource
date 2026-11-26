package slskd

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serverAnswering(t *testing.T, code int, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "k")
}

func TestDownloadReadsWhatWasEnqueued(t *testing.T) {
	cases := []struct {
		name string
		code int
		body string
		want error // nil: accepted
	}{
		{"enqueued", 201, `{"enqueued":[{"id":"1"}],"failed":[]}`, nil},
		{"nothing enqueued", 201, `{"enqueued":[],"failed":[]}`, ErrNotEnqueued},
		{"failed", 201, `{"enqueued":[],"failed":[{"filename":"a.flac","message":"already in progress"}]}`, ErrNotEnqueued},
		{"no body", 201, ``, nil},
		{"another shape", 201, `[]`, nil},
		{"null lists", 201, `{"enqueued":null,"failed":null}`, nil},
	}
	for _, c := range cases {
		err := serverAnswering(t, c.code, c.body).Download(context.Background(), "u", `a\b.flac`, 1)
		if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
}

func TestErrorsCarryTheReasonAndTheKind(t *testing.T) {
	err := serverAnswering(t, 409, `"The server connection must be connected and logged in to perform a search (currently: Disconnected)"`).
		do(context.Background(), http.MethodPost, "/searches", map[string]any{}, nil)
	if !errors.Is(err, ErrNotConnected) || !strings.Contains(err.Error(), "currently: Disconnected") {
		t.Errorf("409: got %v", err)
	}
	err = serverAnswering(t, 500, "User Tubbyzzzt appears to be offline").Download(context.Background(), "Tubbyzzzt", "a", 1)
	if err == nil || !strings.Contains(err.Error(), "appears to be offline") || errors.Is(err, ErrNotConnected) {
		t.Errorf("500: got %v", err)
	}
	err = serverAnswering(t, 429, "wait").Download(context.Background(), "u", "a", 1)
	if !errors.Is(err, ErrBusy) {
		t.Errorf("429: got %v", err)
	}
	long := serverAnswering(t, 500, strings.Repeat("x", 5000)).Download(context.Background(), "u", "a", 1)
	if len(long.Error()) > 300 {
		t.Errorf("error text is %d bytes", len(long.Error()))
	}
}
