package main

import "testing"

func TestHostOfPrefersHostAndVetsForwardedHost(t *testing.T) {
	cases := []struct {
		h    map[string]string
		want string
	}{
		{map[string]string{"Host": "10.0.0.5:7010"}, "10.0.0.5:7010"},
		{map[string]string{"Host": "10.0.0.5:7010", "X-Forwarded-Host": "evil.example"}, "10.0.0.5:7010"},
		{map[string]string{"X-Forwarded-Host": "media.lan:8080"}, "media.lan:8080"},
		{map[string]string{"X-Forwarded-Host": "[::1]:7010"}, "[::1]:7010"},
		{map[string]string{"X-Forwarded-Host": "http://evil.example"}, ""},
		{map[string]string{"X-Forwarded-Host": "evil.example/path"}, ""},
		{map[string]string{"X-Forwarded-Host": "user@evil.example"}, ""},
		{map[string]string{"X-Forwarded-Host": "evil example"}, ""},
		{map[string]string{"X-Forwarded-Host": "host:port"}, ""},
		{map[string]string{"X-Forwarded-Host": "a.example?x=1"}, ""},
		{map[string]string{"x-forwarded-host": "bad host", "host": "ok:1"}, "ok:1"},
	}
	for _, c := range cases {
		if got := hostOf(c.h); got != c.want {
			t.Errorf("hostOf(%v) = %q, want %q", c.h, got, c.want)
		}
	}
}
