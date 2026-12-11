package main

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// unopenedAfter is how long a play link may sit unopened before Health says so.
const unopenedAfter = 60 * time.Second

// playWatch counts play links handed to Ether against /play/ requests received,
// so Health can say when Ether was given links but never opened one (usually the
// play host is not allowed in Ether's permissions, or Ether cannot reach it).
type playWatch struct {
	now func() time.Time

	mu      sync.Mutex
	pending time.Time // when the oldest link handed since the last /play/ request was handed; zero when none
	base    string    // the play base of the latest link handed out
}

func newPlayWatch() *playWatch { return &playWatch{now: time.Now} }

// handed records a play link to base given to Ether.
func (w *playWatch) handed(base string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pending.IsZero() {
		w.pending = w.now()
	}
	w.base = base
}

// opened records a /play/ request. It clears the warning.
func (w *playWatch) opened() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending = time.Time{}
}

// state is the latest base handed out ("" before any) and whether a link has
// waited more than unopenedAfter with no /play/ request since.
func (w *playWatch) state() (base string, unopened bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.base, !w.pending.IsZero() && w.now().Sub(w.pending) > unopenedAfter
}

// shownBase is base without credentials, path or query, safe to log or show.
func shownBase(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "(unreadable address)"
	}
	return u.Scheme + "://" + u.Host
}

// playHostOf is the host (no port) Ether must be allowed to reach for base.
func playHostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// playBaseNote is the start-up and Health sentence naming the play address and
// the host to allow in Ether. Without a fixed address it says links follow the
// request's Host.
func playBaseNote(listen, public string, tls bool, handedBase string) string {
	base, err := playBaseFor(listen, public, "", tls)
	if err != nil {
		if handedBase == "" {
			return "play links use the Host of Ether's request (set SLSKSOURCE_PUBLIC_URL to fix the address; allow the host Ether uses for SlskSource under Plugins > SlskSource > Permissions)"
		}
		base = handedBase
	}
	return fmt.Sprintf("play links go to %s (in Ether allow local host %q under Plugins > SlskSource > Permissions)", shownBase(base), playHostOf(base))
}

// playProblems are the reasons Health needs attention about play links.
func playProblems(listen, public string, tls bool, etherURL string, w *playWatch) []string {
	var out []string
	handedBase, unopened := w.state()
	base, err := playBaseFor(listen, public, "", tls)
	if err != nil {
		base = handedBase
	}
	if base != "" && etherURL != "" {
		eu, perr := url.Parse(etherURL)
		if perr == nil && eu.Hostname() != "" && !isLoopbackHost(eu.Hostname()) && isLoopbackHost(playHostOf(base)) {
			out = append(out, fmt.Sprintf("Ether at %s cannot reach %s here: set SLSKSOURCE_PUBLIC_URL to an address Ether can reach", shownBase(etherURL), playHostOf(base)))
		}
	}
	if unopened {
		host := playHostOf(handedBase)
		out = append(out, fmt.Sprintf("Ether was given play links to %s but opened none: allow local host %s under Plugins > SlskSource > Permissions (Ether lists blocked hosts there), and check Ether can reach that address", shownBase(handedBase), host))
	}
	return out
}
