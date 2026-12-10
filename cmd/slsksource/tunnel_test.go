package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	sdk "github.com/braedonsaunders/ether/sdk/go"
)

func TestCheckTunnelPlayBase(t *testing.T) {
	cases := []struct {
		tunnel         bool
		listen, public string
		fail           bool
	}{
		{false, ":7010", "", false},
		{true, "127.0.0.1:7010", "", false},
		{true, ":7010", "http://10.0.0.5:7010", false},
		{true, "0.0.0.0:7010", "", true},
	}
	for _, c := range cases {
		err := checkTunnelPlayBase(c.tunnel, c.listen, c.public, false)
		if (err != nil) != c.fail {
			t.Errorf("%+v: err=%v", c, err)
		}
		if err != nil && !strings.Contains(err.Error(), "SLSKSOURCE_PUBLIC_URL") {
			t.Errorf("error does not name SLSKSOURCE_PUBLIC_URL: %v", err)
		}
	}
}

func TestRequestHostForTunnelIgnoresHost(t *testing.T) {
	h := map[string]string{"Host": "x:1"}
	if got := requestHostFor(true, h); got != "" {
		t.Errorf("tunnel: %q", got)
	}
	if got := requestHostFor(false, h); got != "x:1" {
		t.Errorf("url: %q", got)
	}
}

// fakeEther answers the pairing exchange and the tunnel handshake.
func fakeEther(t *testing.T, goodCode string, connected *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(sdk.PairExchangePath, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Code string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Code != goodCode {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"credential": "cred-1"})
	})
	mux.HandleFunc(sdk.TunnelPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Ether-Plugin-Credential") != "cred-1" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{sdk.TunnelProtocol}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		if _, _, err := ws.Read(r.Context()); err != nil {
			return
		}
		b, _ := json.Marshal(sdk.TunnelFrame{Type: "welcome"})
		_ = ws.Write(r.Context(), websocket.MessageText, b)
		connected.Add(1)
		_, _, _ = ws.Read(r.Context())
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func captureLog(t *testing.T) *lockedWriter {
	w := &lockedWriter{b: &bytes.Buffer{}}
	log.SetOutput(w)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return w
}

func TestConnectEtherPairsAndSavesCredential(t *testing.T) {
	var connected atomic.Int32
	srv := fakeEther(t, "GOOD", &connected)
	t.Setenv("ETHER_PAIRING_CODE", "GOOD")
	logs := captureLog(t)
	dir := t.TempDir()
	p := sdk.New(sdk.Definition{Manifest: sdk.Manifest{ID: "community.slsksource"}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { connectEther(ctx, p, srv.URL, dir, 50*time.Millisecond); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for connected.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if connected.Load() == 0 {
		t.Fatalf("never connected; log: %s", logs.String())
	}
	time.Sleep(50 * time.Millisecond)
	if !strings.Contains(logs.String(), "paired with Ether at "+srv.URL) {
		t.Errorf("log: %s", logs.String())
	}
	if info, err := os.Stat(filepath.Join(dir, "credential")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("credential file: %v %v", info, err)
	}
	cancel()
	<-done

	// A restart without the code reuses the saved credential.
	t.Setenv("ETHER_PAIRING_CODE", "")
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { connectEther(ctx2, p, srv.URL, dir, 50*time.Millisecond); close(done2) }()
	deadline = time.Now().Add(5 * time.Second)
	for connected.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if connected.Load() < 2 {
		t.Fatal("restart without a code did not reconnect")
	}
	cancel2()
	<-done2
}

func TestConnectEtherBadAndMissingCodeLogOneLineAndReturn(t *testing.T) {
	var connected atomic.Int32
	srv := fakeEther(t, "GOOD", &connected)
	p := sdk.New(sdk.Definition{Manifest: sdk.Manifest{ID: "community.slsksource"}})
	for code, want := range map[string]string{"BAD": "refused the pairing code in ETHER_PAIRING_CODE", "": "waiting for a pairing code: set ETHER_PAIRING_CODE"} {
		t.Setenv("ETHER_PAIRING_CODE", code)
		logs := captureLog(t)
		done := make(chan struct{})
		go func() { connectEther(context.Background(), p, srv.URL, t.TempDir(), 50*time.Millisecond); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("code %q: connectEther did not return", code)
		}
		if !strings.Contains(logs.String(), want) {
			t.Errorf("code %q: log %q lacks %q", code, logs.String(), want)
		}
	}
}

func runConnect(t *testing.T, srv *httptest.Server, dir string, connected *atomic.Int32, want int32) {
	t.Helper()
	p := sdk.New(sdk.Definition{Manifest: sdk.Manifest{ID: "community.slsksource"}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { connectEther(ctx, p, srv.URL, dir, 50*time.Millisecond); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for connected.Load() < want && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if connected.Load() < want {
		t.Fatalf("connected %d times, want %d", connected.Load(), want)
	}
}

func TestPairingCodeNewCodeRepairsSpentCodeKeepsCredential(t *testing.T) {
	var connected atomic.Int32
	srv := fakeEther(t, "GOOD", &connected)
	dir := t.TempDir()
	cred := filepath.Join(dir, "credential")

	// First pairing writes the credential and the code's hash (mode 0600).
	t.Setenv("ETHER_PAIRING_CODE", "GOOD")
	runConnect(t, srv, dir, &connected, 1)
	hashFile := filepath.Join(dir, "pairing-code.sha256")
	if info, err := os.Stat(hashFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("hash file: %v %v", info, err)
	}

	// The same spent code still in the environment must not wipe a working credential.
	before, _ := os.ReadFile(cred)
	if got := forgetCredentialForNewCode(dir); got != pairingCodeHash("GOOD") {
		t.Errorf("hash %q", got)
	}
	if after, _ := os.ReadFile(cred); string(after) != string(before) || len(after) == 0 {
		t.Errorf("a spent code removed or changed the credential")
	}

	// A different code drops the saved credential so the SDK pairs again.
	t.Setenv("ETHER_PAIRING_CODE", "OTHER")
	forgetCredentialForNewCode(dir)
	if _, err := os.Stat(cred); !os.IsNotExist(err) {
		t.Errorf("credential still there after a new code: %v", err)
	}

	// No code at all: nothing is touched.
	if err := os.WriteFile(cred, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ETHER_PAIRING_CODE", "")
	if got := forgetCredentialForNewCode(dir); got != "" {
		t.Errorf("hash %q for no code", got)
	}
	if _, err := os.Stat(cred); err != nil {
		t.Errorf("credential removed without a code: %v", err)
	}
}

func TestConnectEtherNewCodeOverStaleCredentialPairsAgain(t *testing.T) {
	var connected atomic.Int32
	srv := fakeEther(t, "GOOD", &connected)
	dir := t.TempDir()
	// A credential from some other Ether and no hash file: the new code must win.
	stale, _ := json.Marshal(map[string]string{"credential": "stale", "url": "http://elsewhere.invalid"})
	if err := os.WriteFile(filepath.Join(dir, "credential"), stale, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ETHER_PAIRING_CODE", "GOOD")
	runConnect(t, srv, dir, &connected, 1)
	if b, _ := os.ReadFile(filepath.Join(dir, "credential")); !strings.Contains(string(b), "cred-1") {
		t.Errorf("credential not replaced: %s", b)
	}
}

type lockedWriter struct {
	mu sync.Mutex
	b  *bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}
