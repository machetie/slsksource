package slskd

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// slskd answers a repeat request for a file it already has queued with
// nothing enqueued and the file under failed, serialised as {} (seen live,
// 28 Nov): the standing transfer is the attempt, not a refusal.
func TestDownloadAlreadyUnderWay(t *testing.T) {
	for _, body := range []string{`{"enqueued":[],"failed":[{}]}`, `{"enqueued":[],"failed":[]}`} {
		downloadAlready(t, body)
	}
}

func downloadAlready(t *testing.T, body string) {
	for _, c := range []struct {
		state string
		want  error
	}{
		{"Queued, Remotely", nil},
		{"InProgress", nil},
		{"Completed, Rejected", ErrNotEnqueued},
		{"Completed, Succeeded", ErrNotEnqueued},
		{"", ErrNotEnqueued}, // no record at all
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				w.WriteHeader(201)
				fmt.Fprint(w, body)
				return
			}
			if c.state == "" {
				fmt.Fprint(w, `{"directories":[]}`)
				return
			}
			fmt.Fprintf(w, `{"directories":[{"files":[{"filename":"a\\b.flac","state":%q}]}]}`, c.state)
		}))
		err := New(srv.URL, "k").Download(t.Context(), "u", `a\b.flac`, 10)
		srv.Close()
		if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s state %q: err %v, want %v", body, c.state, err, c.want)
		}
	}
}
