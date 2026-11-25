// Package search answers Ether's category searches from Soulseek. A search
// there takes seconds and Ether caches what it is told, so the answer waits
// for slskd to call the search complete (bounded by the route's deadline),
// and the same query asked again within a while is answered from memory.
package search

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// Daemon is what search needs from slskd.
type Daemon interface {
	Search(ctx context.Context, text string, quiet time.Duration, responseLimit int) ([]slskd.Response, error)
}

type Searcher struct {
	Daemon       func() (Daemon, bool)
	Store        *library.Store
	LosslessOnly func() bool
	MaxResults   func() int
	// Wait bounds one search; Ether gives the route 10 s.
	Wait time.Duration
	// Quiet is how long slskd waits without a new response before it calls
	// the search complete.
	Quiet time.Duration
	// Fresh is how long an answer is reused for the same query.
	Fresh time.Duration
	Now   func() time.Time

	mu      sync.Mutex
	answers map[string]answer
	flights map[string]*flight
}

type answer struct {
	at       time.Time
	releases []library.Release
}

type flight struct {
	done     chan struct{}
	releases []library.Release
	err      error
}

func (s *Searcher) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Background purposes do not reach Soulseek: only someone about to play, or
// looking at a title, is worth a search on other people's machines.
func worthSearching(purpose string) bool {
	switch purpose {
	case "", "playback", "detail", "interactive":
		return true
	}
	return false
}

// Normalize is the query as Soulseek matches it: words, lower case.
func Normalize(q string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(q) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// Words that say which edition a release is, not what it is called.
var editionWords = map[string]bool{
	"remix": true, "remixes": true, "remixed": true, "remaster": true, "remastered": true, "deluxe": true,
	"edition": true, "version": true, "expanded": true, "anniversary": true, "bonus": true, "single": true,
	"ep": true, "explicit": true, "clean": true, "reissue": true, "special": true, "super": true,
}

// Variants is the searches to run for a normalized query: the query itself,
// then a wider one without repeated words and edition words, when that
// leaves at least two words and differs.
func Variants(q string) []string {
	out := []string{q}
	seen := map[string]bool{}
	var kept []string
	for _, w := range strings.Fields(q) {
		if seen[w] || editionWords[w] {
			continue
		}
		seen[w] = true
		kept = append(kept, w)
	}
	if wide := strings.Join(kept, " "); len(kept) >= 2 && wide != q {
		out = append(out, wide)
	}
	return out
}

// Releases answers one search.
func (s *Searcher) Releases(ctx context.Context, query, purpose string) ([]library.Release, error) {
	q := Normalize(query)
	if q == "" || !worthSearching(purpose) {
		return nil, nil
	}
	fresh := s.Fresh
	if fresh <= 0 {
		fresh = 30 * time.Minute
	}
	s.mu.Lock()
	if s.answers == nil {
		s.answers, s.flights = map[string]answer{}, map[string]*flight{}
	}
	if a, ok := s.answers[q]; ok && s.now().Sub(a.at) < fresh {
		s.mu.Unlock()
		return a.releases, nil
	}
	fl, running := s.flights[q]
	if !running {
		fl = &flight{done: make(chan struct{})}
		s.flights[q] = fl
		go s.run(q, fl)
	}
	s.mu.Unlock()
	select {
	case <-fl.done:
		return fl.releases, fl.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// run is one search for everyone waiting on the query; it outlives the
// request that started it, so a caller that gave up early does not waste it.
func (s *Searcher) run(q string, fl *flight) {
	defer close(fl.done)
	wait, quiet := s.Wait, s.Quiet
	if wait <= 0 {
		// Ether gives the route 10 s; a search still running by then is stopped and
		// answered with what it has, which takes about another second.
		wait = 6 * time.Second
	}
	if quiet <= 0 {
		// The first answer to a search often arrives 2 to 3 s in, later through a proxy: a
		// shorter quiet period ends the search before anyone has answered.
		quiet = 5 * time.Second
	}
	d, ok := s.Daemon()
	if !ok {
		s.finish(q, fl, nil, errNotConfigured)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	started := time.Now()
	// The query as asked and a wider one run side by side: Soulseek matches every word against
	// a file's path, so "artist title remix" misses the folder that is just "artist - title".
	queries := Variants(q)
	results := make([][]slskd.Response, len(queries))
	errs := make([]error, len(queries))
	var wg sync.WaitGroup
	for i, text := range queries {
		wg.Add(1)
		go func(i int, text string) {
			defer wg.Done()
			results[i], errs[i] = d.Search(ctx, text, quiet, 100)
		}(i, text)
	}
	wg.Wait()
	// One search failing does not lose the other's answer.
	failed := 0
	for _, e := range errs {
		if e != nil {
			failed++
		}
	}
	if failed == len(queries) {
		s.finish(q, fl, nil, errs[0])
		return
	}
	var responses []slskd.Response
	for i := range queries {
		if errs[i] == nil {
			responses = append(responses, results[i]...)
		}
	}
	limit := 30
	if s.MaxResults != nil && s.MaxResults() > 0 {
		limit = s.MaxResults()
	}
	losslessOnly := s.LosslessOnly != nil && s.LosslessOnly()
	// Folders that answered the query as asked come first and take two thirds of the answer;
	// the wider search fills the rest, so it adds to the exact matches and never crowds them out.
	all := library.Group(responses, losslessOnly, 0, s.now())
	exact := map[string]bool{}
	if errs[0] == nil {
		for _, r := range library.Group(results[0], losslessOnly, 0, s.now()) {
			exact[r.ID] = true
		}
	}
	var first, rest []library.Release
	for _, r := range all {
		if exact[r.ID] {
			first = append(first, r)
		} else {
			rest = append(rest, r)
		}
	}
	keep := limit * 2 / 3
	if len(rest) == 0 || len(first) < keep {
		keep = len(first)
	}
	releases := append([]library.Release{}, first[:min(keep, len(first))]...)
	for _, r := range rest {
		if len(releases) >= limit {
			break
		}
		releases = append(releases, r)
	}
	for _, r := range first[min(keep, len(first)):] {
		if len(releases) >= limit {
			break
		}
		releases = append(releases, r)
	}
	s.Store.Add(releases, s.now())
	log.Printf("slsksource: search %q (%d searches side by side): %d answers, %d releases in %s", q, len(queries), len(responses), len(releases), time.Since(started).Round(100*time.Millisecond))
	s.finish(q, fl, releases, nil)
}

func (s *Searcher) finish(q string, fl *flight, releases []library.Release, err error) {
	fl.releases, fl.err = releases, err
	s.mu.Lock()
	delete(s.flights, q)
	if err == nil {
		s.answers[q] = answer{at: s.now(), releases: releases}
		for k, a := range s.answers {
			if s.now().Sub(a.at) > 2*time.Hour {
				delete(s.answers, k)
			}
		}
	}
	s.mu.Unlock()
}

type notConfigured struct{}

func (notConfigured) Error() string { return "SlskSource has no settings yet" }

var errNotConfigured error = notConfigured{}
