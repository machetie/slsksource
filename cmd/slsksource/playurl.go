package main

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// playBaseFor is the address Ether is given to fetch a play from. The public
// URL (SLSKSOURCE_PUBLIC_URL) wins; else the listen address when it names a
// host; else, for a wildcard listen (":7010", "0.0.0.0:7010", "[::]:7010"),
// the Host the calling request used. It never returns a wildcard host.
func playBaseFor(listen, public, requestHost string, tls bool) (string, error) {
	if public != "" {
		u, err := url.Parse(public)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", fmt.Errorf("SLSKSOURCE_PUBLIC_URL=%q is not an http:// or https:// address", public)
		}
		return strings.TrimRight(public, "/"), nil
	}
	scheme := "http"
	if tls {
		scheme = "https"
	}
	host, _, err := net.SplitHostPort(listen)
	if err == nil && host != "" && !net.ParseIP(host).IsUnspecified() {
		return scheme + "://" + listen, nil
	}
	if requestHost == "" {
		return "", fmt.Errorf("SLSKSOURCE_LISTEN=%q has no host to hand to Ether and the request did not say which host it used: set SLSKSOURCE_PUBLIC_URL (such as http://192.168.1.20:7010)", listen)
	}
	return scheme + "://" + requestHost, nil
}

// hostOf is the Host header the call reached us with ("" when unknown). The
// request's own Host wins; X-Forwarded-Host is used only when Host is absent and
// the value is a plain host[:port].
func hostOf(headers map[string]string) string {
	get := func(name string) string {
		for k, v := range headers {
			if strings.EqualFold(k, name) {
				return strings.TrimSpace(strings.Split(v, ",")[0])
			}
		}
		return ""
	}
	if h := get("Host"); h != "" {
		return h
	}
	if h := get("X-Forwarded-Host"); validHostPort(h) {
		return h
	}
	return ""
}

// validHostPort reports whether v is a syntactically plain host[:port]: no
// scheme, path, query, userinfo or spaces.
func validHostPort(v string) bool {
	if v == "" || strings.ContainsAny(v, " \t\r\n/\\?#@") {
		return false
	}
	u, err := url.Parse("http://" + v)
	if err != nil || u.User != nil || u.Host != v || u.Path != "" || u.Hostname() == "" {
		return false
	}
	if p := u.Port(); p != "" {
		for _, c := range p {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return true
}
