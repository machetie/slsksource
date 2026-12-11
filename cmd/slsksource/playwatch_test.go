package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func clockedWatch() (*playWatch, *time.Time) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	w := newPlayWatch()
	w.now = func() time.Time { return now }
	return w, &now
}

func TestPlayWatchUnopenedAfterSixtySeconds(t *testing.T) {
	w, now := clockedWatch()
	if _, bad := w.state(); bad {
		t.Fatal("no link handed yet, must not warn")
	}
	w.handed("http://gluetun:7010")
	*now = now.Add(60 * time.Second)
	if _, bad := w.state(); bad {
		t.Fatal("exactly 60 s is not yet more than 60 s")
	}
	*now = now.Add(time.Second)
	base, bad := w.state()
	if !bad || base != "http://gluetun:7010" {
		t.Fatalf("state = %q, %v; want warning for gluetun", base, bad)
	}
	// A later link does not restart the clock.
	w.handed("http://gluetun:7010")
	if _, bad := w.state(); !bad {
		t.Fatal("a second link must not reset the wait")
	}
	w.opened()
	if _, bad := w.state(); bad {
		t.Fatal("a /play/ request must clear the warning")
	}
	// A link handed after the open starts a new wait.
	w.handed("http://gluetun:7010")
	*now = now.Add(30 * time.Second)
	if _, bad := w.state(); bad {
		t.Fatal("new link is only 30 s old")
	}
	*now = now.Add(31 * time.Second)
	if _, bad := w.state(); !bad {
		t.Fatal("new link unopened for 61 s must warn")
	}
}

func TestPlayWatchRaceSafe(t *testing.T) {
	w := newPlayWatch()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				w.handed("http://a:1")
				w.opened()
				w.state()
			}
		}()
	}
	wg.Wait()
}

func TestPlayProblemsUnopenedMessage(t *testing.T) {
	w, now := clockedWatch()
	w.handed("http://gluetun:7010")
	*now = now.Add(2 * time.Minute)
	got := strings.Join(playProblems(w), "; ")
	for _, want := range []string{"http://gluetun:7010", "opened none", "allow local host gluetun", "Permissions"} {
		if !strings.Contains(got, want) {
			t.Errorf("problem %q lacks %q", got, want)
		}
	}
	w.opened()
	if p := playProblems(w); len(p) != 0 {
		t.Errorf("after /play/ got %v, want none", p)
	}
}

// A fresh watch has no problems whatever the layout: in particular a Docker
// SlskSource paired with Ether on the same machine over its LAN address, with play
// links on 127.0.0.1 (the installer's layout), must not need attention.
func TestPlayProblemsNoneWhenNothingUnopened(t *testing.T) {
	if p := playProblems(newPlayWatch()); len(p) != 0 {
		t.Fatalf("fresh watch: problems %v, want none", p)
	}
}

func TestPlayBaseNote(t *testing.T) {
	got := playBaseNote("0.0.0.0:7010", "http://gluetun:7010", false, "")
	want := `play links go to http://gluetun:7010 (in Ether allow local host "gluetun" under Plugins > SlskSource > Permissions)`
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if n := playBaseNote("0.0.0.0:7010", "", false, ""); !strings.Contains(n, "Host of Ether's request") {
		t.Errorf("wildcard note = %q", n)
	}
	if n := playBaseNote("0.0.0.0:7010", "", false, "http://10.0.0.9:7010"); !strings.Contains(n, `"10.0.0.9"`) {
		t.Errorf("wildcard note after a link = %q", n)
	}
}

func TestShownBaseHidesSecrets(t *testing.T) {
	got := shownBase("http://user:pw@host:7010/play?sig=abc")
	if got != "http://host:7010" {
		t.Errorf("shownBase = %q", got)
	}
}
