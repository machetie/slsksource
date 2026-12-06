package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func call(h http.Handler, method, target, remote string, hdr map[string]string) int {
	r := httptest.NewRequest(method, target, nil)
	r.RemoteAddr = remote
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

var ok = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

func TestConfigureWithoutTokenIsLoopbackOnly(t *testing.T) {
	h := guardEther("", ok)
	if c := call(h, "POST", "/ether/configure", "192.168.1.5:4000", nil); c != http.StatusForbidden {
		t.Errorf("remote configure: %d, want 403", c)
	}
	if c := call(h, "POST", "/ether/configure", "127.0.0.1:4000", nil); c != http.StatusOK {
		t.Errorf("loopback configure: %d, want 200", c)
	}
	if c := call(h, "POST", "/ether/configure", "[::1]:4000", nil); c != http.StatusOK {
		t.Errorf("ipv6 loopback configure: %d, want 200", c)
	}
	if c := call(h, "GET", "/manifest.json", "192.168.1.5:4000", nil); c != http.StatusOK {
		t.Errorf("manifest: %d, want 200", c)
	}
}

func TestTokenIsRequiredOnEtherRoutes(t *testing.T) {
	h := guardEther("s3cret", ok)
	for _, path := range []string{"/ether/configure", "/ether/search", "/ether/open/x", "/ether/files/x"} {
		if c := call(h, "POST", path, "127.0.0.1:1", nil); c != http.StatusUnauthorized {
			t.Errorf("%s without token: %d, want 401", path, c)
		}
		if c := call(h, "POST", path+"?token=nope", "127.0.0.1:1", nil); c != http.StatusUnauthorized {
			t.Errorf("%s wrong token: %d, want 401", path, c)
		}
		if c := call(h, "POST", path+"?token=s3cret", "10.0.0.9:1", nil); c != http.StatusOK {
			t.Errorf("%s query token: %d, want 200", path, c)
		}
		if c := call(h, "POST", path, "10.0.0.9:1", map[string]string{credentialHeader: "s3cret"}); c != http.StatusOK {
			t.Errorf("%s header token: %d, want 200", path, c)
		}
	}
	if c := call(h, "GET", "/manifest.json", "10.0.0.9:1", nil); c != http.StatusOK {
		t.Errorf("manifest stays open: %d", c)
	}
}

func TestLoopbackListen(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1:7010": true, "[::1]:7010": true, "localhost:7010": true, "0.0.0.0:7010": false, ":7010": false, "10.0.0.2:7010": false} {
		if got := loopbackListen(addr); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}
