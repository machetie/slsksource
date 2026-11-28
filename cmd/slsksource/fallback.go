package main

import (
	"context"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/machetie/slsksource/internal/library"
)

// A song must play. When the file Ether asked for cannot be had (its
// uploaders refuse, are gone, send nothing or stop part way), a request that
// starts at the first byte is answered with another copy of the same song:
// any user, any format, any size. The choice is remembered, so the requests
// that follow for the same file are answered from the same copy. One answer
// never carries bytes of two copies; a listener that asks for a later part
// of the file after the move gets that part of the new copy.

// songPlayer is the part of serve.Server that fallback uses.
type songPlayer interface {
	Attempt(w http.ResponseWriter, r *http.Request, user string, f library.File) (bool, error)
	Cooling(user string, f library.File) (string, bool)
	Users(user string, f library.File) []string
}

type fallback struct {
	player songPlayer
	// find lists other copies of the song in f, best first, leaving out the
	// users skip names.
	find func(ctx context.Context, f library.File, skip func(user string) bool) ([]library.Copy, error)
	now  func() time.Time

	mu   sync.Mutex
	subs map[string]*substitute
}

const (
	// subKeep is how long a chosen copy stands in for a file.
	subKeep = 6 * time.Hour
	// subNone is how long "there is no other copy" is believed.
	subNone = 2 * time.Minute
	// subTries is how many other copies one request may move through.
	subTries = 2
	// subFind bounds the search for another copy.
	subFind = 8 * time.Second
)

type substitute struct {
	mu    sync.Mutex // held while another copy is being looked for
	user  string     // the copy in use ("" while it is the file itself)
	file  library.File
	tried map[string]bool
	none  time.Time // when no other copy was found
	used  time.Time
}

func (fb *fallback) clock() time.Time {
	if fb.now != nil {
		return fb.now()
	}
	return time.Now()
}

func (fb *fallback) entry(user string, f library.File) *substitute {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	now := fb.clock()
	if fb.subs == nil {
		fb.subs = map[string]*substitute{}
	}
	for k, v := range fb.subs {
		if now.Sub(v.used) > subKeep {
			delete(fb.subs, k)
		}
	}
	key := user + "\x00" + f.Remote
	e := fb.subs[key]
	if e == nil {
		e = &substitute{tried: map[string]bool{user: true}}
		fb.subs[key] = e
	}
	e.used = now
	return e
}

// current is the copy that answers for f now: f itself, or the one chosen.
func (fb *fallback) current(user string, f library.File) (string, library.File) {
	e := fb.entry(user, f)
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if e.user != "" {
		return e.user, e.file
	}
	return user, f
}

// next moves f on from the copy that just failed (failedUser's) to another,
// looking for one if need be. ok is false when there is none.
func (fb *fallback) next(ctx context.Context, user string, f library.File, failedUser string, failedFile library.File) (string, library.File, bool) {
	e := fb.entry(user, f)
	e.mu.Lock()
	defer e.mu.Unlock()
	fb.mu.Lock()
	if cu, cf := e.user, e.file; cu != "" && (cu != failedUser || cf.Remote != failedFile.Remote) {
		fb.mu.Unlock()
		return cu, cf, true // another request has moved it on meanwhile
	}
	e.tried[failedUser] = true
	// Nor anybody the failed copy's own play has asked or may ask: the very
	// same file must not be asked of a user twice.
	fb.mu.Unlock()
	asked := fb.player.Users(failedUser, failedFile)
	fb.mu.Lock()
	for _, u := range asked {
		e.tried[u] = true
	}
	recently := !e.none.IsZero() && fb.clock().Sub(e.none) < subNone
	skip := map[string]bool{}
	for u := range e.tried {
		skip[u] = true
	}
	fb.mu.Unlock()
	if recently {
		return "", library.File{}, false
	}
	// The search is not the listener's to cut short: what it finds serves
	// the next request too.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), subFind)
	copies, err := fb.find(fctx, f, func(u string) bool { return skip[u] })
	cancel()
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if err != nil {
		// Not asked again for a while either: a search is not free.
		e.none = fb.clock()
		log.Printf("slsksource: %s: looking for another copy: %v", path.Base(f.Path), err)
		return "", library.File{}, false
	}
	if len(copies) == 0 {
		e.none = fb.clock()
		log.Printf("slsksource: %s: no other copy of the song was found", path.Base(f.Path))
		return "", library.File{}, false
	}
	c := copies[0]
	e.user, e.file = c.User, c.File
	log.Printf("slsksource: %s cannot be had from %s; playing another copy instead: %s from %s (%d bytes)",
		path.Base(f.Path), failedUser, path.Base(strings.ReplaceAll(c.File.Remote, `\`, "/")), c.User, c.File.Size)
	return c.User, c.File, true
}

// settled is the copy that answers for f now, after going back to the file
// itself when the copy that stood in has failed too and the file may be had
// again.
func (fb *fallback) settled(user string, f library.File) (string, library.File) {
	cu, cf := fb.current(user, f)
	if cu != user || cf.Remote != f.Remote {
		if _, dead := fb.player.Cooling(cu, cf); dead {
			if _, still := fb.player.Cooling(user, f); !still {
				fb.back(user, f)
				return user, f
			}
		}
	}
	return cu, cf
}

// back makes f answer for itself again.
func (fb *fallback) back(user string, f library.File) {
	e := fb.entry(user, f)
	fb.mu.Lock()
	defer fb.mu.Unlock()
	e.user, e.file = "", library.File{}
}

// fromStart is whether the request asks for the file from its first byte.
func fromStart(r *http.Request) bool {
	h := strings.TrimSpace(r.Header.Get("Range"))
	return h == "" || strings.HasPrefix(strings.ReplaceAll(h, " ", ""), "bytes=0-")
}

// Play answers a request for f, with another copy of the song when f itself
// cannot be had and nothing of it has been sent.
func (fb *fallback) Play(w http.ResponseWriter, r *http.Request, user string, f library.File) {
	cu, cf := fb.settled(user, f)
	for n := 0; ; n++ {
		answered, err := fb.player.Attempt(w, r, cu, cf)
		if answered {
			return
		}
		// Only a copy that has been given up on is replaced: one that is
		// merely slow, or that slskd could not be asked for just now, is not.
		_, dead := fb.player.Cooling(cu, cf)
		if n >= subTries || r.Context().Err() != nil || !fromStart(r) || !dead {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		nu, nf, ok := fb.next(r.Context(), user, f, cu, cf)
		if !ok {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		cu, cf = nu, nf
	}
}

// Unavailable is whether opening f is pointless right now: the copy in use
// is cooling and no other can take its place. Otherwise the copy to start is
// returned.
func (fb *fallback) Unavailable(user string, f library.File) (cu string, cf library.File, reason string, unavailable bool) {
	cu, cf = fb.settled(user, f)
	reason, cooling := fb.player.Cooling(cu, cf)
	if !cooling {
		return cu, cf, "", false
	}
	e := fb.entry(user, f)
	fb.mu.Lock()
	hopeless := !e.none.IsZero() && fb.clock().Sub(e.none) < subNone
	fb.mu.Unlock()
	if hopeless {
		return cu, cf, reason, true
	}
	return cu, cf, "", false // the play will look for another copy
}
