package main

import (
	"crypto/subtle"
	"net"
	"net/http"
	"strings"
)

// credentialHeader is the header Ether sends a remote plugin's credential in
// (X-Ether-Plugin-Credential; stock Ether 0.3.30 sends none in URL mode).
const credentialHeader = "X-Ether-Plugin-Credential"

// guardEther protects the /ether/ routes (settings, search, files, open).
//
// With a token set, every /ether/ call must carry it: in the credential
// header, or as the query parameter "token" (Ether keeps the query of the URL
// the plugin was added with and sends it on each call, so adding the plugin as
// https://host:7010/manifest.json?token=SECRET works on stock Ether).
// Without a token, /ether/configure (it can point the service at another
// slskd and so at another API-key receiver) is accepted from a loopback caller
// only, which is where Ether runs in the default setup.
// The manifest, the static assets and /play stay open.
func guardEther(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/ether/") {
			next.ServeHTTP(w, r)
			return
		}
		switch {
		case token != "":
			got := r.Header.Get(credentialHeader)
			if got == "" {
				got = r.URL.Query().Get("token")
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		case r.URL.Path == "/ether/configure" && !isLoopback(r.RemoteAddr):
			http.Error(w, "settings can only be saved from this machine unless SLSKSOURCE_TOKEN is set", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopback(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// loopbackListen is whether a listen address binds loopback only.
func loopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
