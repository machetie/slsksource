package slskd

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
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

func TestAnErrorBodyIsCutOnACharacterBoundary(t *testing.T) {
	for _, pad := range []string{"", "x"} { // shifts the cut across a character's bytes
		body := pad + strings.Repeat("é", 200) + strings.Repeat("日", 100)
		err := serverAnswering(t, 500, body).Download(context.Background(), "u", "a", 1)
		if !utf8.ValidString(err.Error()) {
			t.Errorf("pad %q: invalid UTF-8 in %q", pad, err.Error())
		}
		if !strings.Contains(err.Error(), "é") || len(said([]byte(body))) > 164 {
			t.Errorf("pad %q: %q", pad, err.Error())
		}
	}
}

// recorder is a fake slskd that answers by method and remembers what it saw.
type recorder struct {
	mu    sync.Mutex
	seen  []string
	post  func(w http.ResponseWriter, r *http.Request)
	other func(w http.ResponseWriter, r *http.Request)
}

func (f *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.seen = append(f.seen, r.Method)
	f.mu.Unlock()
	if r.Method == http.MethodPost && f.post != nil {
		f.post(w, r)
		return
	}
	if f.other != nil {
		f.other(w, r)
		return
	}
	w.WriteHeader(200)
}

func (f *recorder) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.seen {
		if m == method {
			n++
		}
	}
	return n
}

func TestASearchWhosePostFailedIsNotStartedWhateverTheStatus(t *testing.T) {
	for _, c := range []struct {
		code int
		kind error
	}{{409, ErrNotConnected}, {500, nil}, {400, nil}} {
		f := &recorder{post: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(c.code) }}
		srv := httptest.NewServer(f)
		_, err := New(srv.URL, "k").Search(context.Background(), "x", time.Second, 10)
		srv.Close()
		if !errors.Is(err, ErrNotStarted) {
			t.Errorf("%d: %v is not ErrNotStarted", c.code, err)
		}
		if c.kind != nil && !errors.Is(err, c.kind) {
			t.Errorf("%d: the cause stays reachable: %v", c.code, err)
		}
	}
	// A server that is not there at all.
	srv := httptest.NewServer(http.NotFoundHandler())
	c := New(srv.URL, "k")
	srv.Close()
	if _, err := c.Search(context.Background(), "x", time.Second, 10); !errors.Is(err, ErrNotStarted) || !errors.Is(err, ErrUnreachable) {
		t.Errorf("refused connection: %v", err)
	}
}

func TestASearchSlskdAcceptedIsNeverNotStarted(t *testing.T) {
	f := &recorder{other: func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(429)
			return
		}
		w.WriteHeader(200)
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	_, err := New(srv.URL, "k").Search(context.Background(), "x", time.Second, 10)
	if err == nil || errors.Is(err, ErrNotStarted) {
		t.Errorf("a failure after the POST was accepted: %v", err)
	}
	if f.count(http.MethodPost) != 1 {
		t.Errorf("one POST: %d", f.count(http.MethodPost))
	}
}

func TestAPostThatTimesOutIsNotClaimedNotStartedAndTheSearchIsDeleted(t *testing.T) {
	f := &recorder{post: func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond); w.WriteHeader(200) }}
	srv := httptest.NewServer(f)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_, err := New(srv.URL, "k").Search(ctx, "x", time.Second, 10)
	if err == nil || errors.Is(err, ErrNotStarted) {
		t.Errorf("slskd may be running it, so it is not 'not started': %v", err)
	}
	for i := 0; i < 100 && f.count(http.MethodDelete) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if f.count(http.MethodDelete) != 1 || f.count(http.MethodPut) != 1 {
		t.Errorf("the search is stopped and deleted: %v", f.seen)
	}
}

func TestA429OnPostIsRetriedAndStillNotStartedWhenItKeeps(t *testing.T) {
	f := &recorder{post: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) }}
	srv := httptest.NewServer(f)
	defer srv.Close()
	_, err := New(srv.URL, "k").Search(context.Background(), "x", time.Second, 10)
	if !errors.Is(err, ErrNotStarted) || !errors.Is(err, ErrBusy) {
		t.Errorf("%v", err)
	}
	if f.count(http.MethodPost) != 4 {
		t.Errorf("1 try and 3 retries: %d", f.count(http.MethodPost))
	}
}

func TestTransferIsTheNewestRecordOfTheFile(t *testing.T) {
	body := `{"directories":[{"files":[
		{"filename":"a.flac","state":"Queued, Remotely","requestedAt":"2026-11-26T05:59:10.5Z"},
		{"filename":"a.flac","state":"Completed, Rejected","requestedAt":"2026-11-26T05:58:51.1234567Z"},
		{"filename":"b.flac","state":"InProgress","requestedAt":"2026-11-26T06:30:00Z"}]}]}`
	tr, ok, err := serverAnswering(t, 200, body).Transfer(context.Background(), "u", "a.flac")
	if err != nil || !ok || tr.State != "Queued, Remotely" {
		t.Errorf("got %+v %v %v", tr, ok, err)
	}
	// Without times, the later in the list, as before.
	body = `{"directories":[{"files":[{"filename":"a.flac","state":"one"},{"filename":"a.flac","state":"two"}]}]}`
	if tr, _, _ := serverAnswering(t, 200, body).Transfer(context.Background(), "u", "a.flac"); tr.State != "two" {
		t.Errorf("got %+v", tr)
	}
}

func TestA409OutsideTheSearchRoutesIsNotNotConnected(t *testing.T) {
	err := serverAnswering(t, 409, "conflict").Download(context.Background(), "u", "a", 1)
	if err == nil || errors.Is(err, ErrNotConnected) {
		t.Errorf("got %v", err)
	}
}

func TestADownloadRefusedBecauseSlskdIsLoggedOutIsNotTheUsersFault(t *testing.T) {
	err := serverAnswering(t, 500, "The server connection must be connected and logged in to fetch user information (currently: Disconnected)").
		Download(context.Background(), "u", "a", 1)
	if !errors.Is(err, ErrNotConnected) {
		t.Errorf("got %v", err)
	}
}

func TestCancelStopsThenRemovesTheNewestTransfer(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"directories":[{"files":[{"id":"abc","filename":"a\\b.flac","state":"Requested"}]}]}`))
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	c := New(srv.URL, "k")
	if err := c.Cancel(context.Background(), "u v", `a\b.flac`); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /api/v0/transfers/downloads/u%20v", "DELETE /api/v0/transfers/downloads/u%20v/abc", "DELETE /api/v0/transfers/downloads/u%20v/abc?remove=true"}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls %q, want %q", calls, want)
	}
	// A transfer slskd does not know is not an error.
	calls = nil
	if err := c.Cancel(context.Background(), "u v", `other.flac`); err != nil || len(calls) != 1 {
		t.Fatalf("unknown transfer: err %v, calls %q", err, calls)
	}
}

func TestAWrongApiKeyIsNamedAsSuch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer srv.Close()
	_, _, err := New(srv.URL, "bad").LoggedIn(context.Background())
	if err == nil || !strings.Contains(err.Error(), "API key") {
		t.Errorf("%v", err)
	}
}

func TestACompletedSearchWithNoResponsesYetIsGivenTimeToFinalize(t *testing.T) {
	var mu sync.Mutex
	reads := 0
	f := &recorder{other: func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/responses") {
			mu.Lock()
			reads++
			n := reads
			mu.Unlock()
			if n < 3 {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`[{"username":"u","files":[{"filename":"a\\b.flac","size":1}]}]`))
			return
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"isComplete":true,"state":"Completed","responseCount":0}`))
			return
		}
		w.WriteHeader(204)
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	out, err := New(srv.URL, "k").Search(context.Background(), "x", time.Second, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("got %d responses, want 1: a completed search whose responses are still being written must not read as empty", len(out))
	}
}
