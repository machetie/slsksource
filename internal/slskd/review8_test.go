package slskd

import (
	"context"
	"errors"
	"testing"
)

// The anchored "not connected" match, against bodies as slskd could write them.
func TestZLNotConnectedBodies(t *testing.T) {
	const s = "The server connection must be connected and logged in to fetch user endpoint (currently: Disconnected)"
	cases := []struct {
		name string
		code int
		body string
		want bool
	}{
		{"json quoted 500", 500, `"` + s + `"`, true},
		{"plain 500", 500, s, true},
		{"leading space 500", 500, "  " + s, true},
		{"leading newline 500", 500, "\r\n" + s, true},
		{"BOM plain 500", 500, "\xef\xbb\xbf" + s, true},
		{"BOM quoted 500", 500, "\xef\xbb\xbf\"" + s + "\"", true},
		{"json object 500", 500, `{"message":"` + s + `"}`, true},
		{"500 mid sentence", 500, "Failed: " + s, false},
		{"500 user named so", 500, "User must be connected and logged in appears to be offline", false},
		{"500 other", 500, "User bob appears to be offline", false},
		{"400 with sentence", 400, s, false},
		{"403 with sentence", 403, s, false},
		{"404 with sentence", 404, s, false},
		{"409 with sentence on downloads", 409, s, false},
		{"503 with sentence", 503, s, false},
		{"201 failed entry", 201, `{"enqueued":[],"failed":["` + s + `"]}`, false},
		{"201 failed entry real shape", 201, `{"enqueued":[],"failed":[{"filename":"x","reason":"Error: ` + s + `"}]}`, false},
	}
	for _, c := range cases {
		err := serverAnswering(t, c.code, c.body).Download(context.Background(), "u", `a\b.flac`, 1)
		got := errors.Is(err, ErrNotConnected)
		if got != c.want {
			t.Errorf("%s: ErrNotConnected=%v want %v (err %v)", c.name, got, c.want, err)
		}
		if c.code == 201 && !errors.Is(err, ErrNotEnqueued) {
			t.Errorf("%s: want ErrNotEnqueued, got %v", c.name, err)
		}
	}
}
