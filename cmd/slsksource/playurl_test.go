package main

import "testing"

func TestPlayBaseNeverUsesAWildcardHost(t *testing.T) {
	cases := []struct {
		listen, public, host string
		tls                  bool
		want                 string
		fail                 bool
	}{
		{"127.0.0.1:7010", "", "", false, "http://127.0.0.1:7010", false},
		{"127.0.0.1:7010", "", "other:1", false, "http://127.0.0.1:7010", false},
		{":7010", "", "10.0.0.5:7010", false, "http://10.0.0.5:7010", false},
		{"0.0.0.0:7010", "", "plugin.lan:7010", true, "https://plugin.lan:7010", false},
		{"[::]:7010", "", "10.0.0.5:7010", false, "http://10.0.0.5:7010", false},
		{":7010", "https://songs.example.org/", "10.0.0.5:7010", false, "https://songs.example.org", false},
		{"0.0.0.0:7010", "", "", false, "", true},
		{":7010", "songs.example.org", "", false, "", true},
	}
	for _, c := range cases {
		got, err := playBaseFor(c.listen, c.public, c.host, c.tls)
		if (err != nil) != c.fail || got != c.want {
			t.Errorf("%+v: got %q, %v", c, got, err)
		}
	}
}
