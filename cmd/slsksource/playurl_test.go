package main

import (
	"errors"
	"testing"

	sdk "github.com/braedonsaunders/ether/sdk/go"
	"github.com/machetie/slsksource/internal/library"
)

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

func TestANegativeOrTooLargeFileIndexIs400(t *testing.T) {
	r := library.Release{Files: []library.File{{Path: "a"}, {Path: "b"}}}
	for _, n := range []int{-1, 2, 99} {
		n := n
		err := badFileIndex(r, sdk.OpenStreamRequest{FileIndex: &n})
		var re *sdk.RouteError
		if !errors.As(err, &re) || re.Status != 400 {
			t.Errorf("%d: %v", n, err)
		}
	}
	ok := 1
	if err := badFileIndex(r, sdk.OpenStreamRequest{FileIndex: &ok}); err != nil {
		t.Error(err)
	}
}

func TestOpenWithoutAFileOnAMultiFileReleaseIs400(t *testing.T) {
	r := library.Release{Files: []library.File{{Path: "a"}, {Path: "b"}}}
	for _, req := range []sdk.OpenStreamRequest{{}, {File: "nope"}} {
		err := badFileIndex(r, req)
		var re *sdk.RouteError
		if !errors.As(err, &re) || re.Status != 400 {
			t.Errorf("%+v: %v", req, err)
		}
	}
	if err := badFileIndex(r, sdk.OpenStreamRequest{File: "b"}); err != nil {
		t.Error(err)
	}
	one := library.Release{Files: []library.File{{Path: "a"}}}
	if err := badFileIndex(one, sdk.OpenStreamRequest{}); err != nil {
		t.Error(err)
	}
}
