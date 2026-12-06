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

// hostOf is the Host header the call reached us with ("" when unknown).
func hostOf(headers map[string]string) string {
	for _, name := range []string{"X-Forwarded-Host", "Host"} {
		for k, v := range headers {
			if strings.EqualFold(k, name) && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(strings.Split(v, ",")[0])
			}
		}
	}
	return ""
}
