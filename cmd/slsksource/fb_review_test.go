package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

type fake struct {
	arrived map[string]bool
	cool    map[string]bool
	failing map[string]bool
	calls   []string
}

func (p *fake) Attempt(w http.ResponseWriter, r *http.Request, user string, f library.File) (bool, error) {
	p.calls = append(p.calls, user)
	if p.failing[user] {
		return false, errors.New("fail " + user)
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", "1")
	}
	w.Write([]byte("bytes of " + user))
	return true, nil
}
func (p *fake) Arrived(u string, f library.File) bool           { return p.arrived[u] }
func (p *fake) Cooling(u string, f library.File) (string, bool) { return "x", p.cool[u] }

func TestReviewHotLoopOnFindError(t *testing.T) {
	var finds int32
	p := &fake{failing: map[string]bool{"A": true}}
	fb := &fallback{player: p, find: func(ctx context.Context, f library.File, skip func(string) bool) ([]library.Copy, error) {
		atomic.AddInt32(&finds, 1)
		return nil, context.DeadlineExceeded
	}}
	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		fb.Play(w, httptest.NewRequest("GET", "/", nil), "A", library.File{Path: "a.flac", Remote: `x\a.flac`})
	}
	t.Logf("finds after 5 failing plays with find error: %d", finds)
}

func TestReviewSubstituteDiesAfterBytesPartialGone(t *testing.T) {
	p := &fake{failing: map[string]bool{"A": true}, arrived: map[string]bool{}}
	fb := &fallback{player: p}
	n := 0
	fb.find = func(ctx context.Context, f library.File, skip func(string) bool) ([]library.Copy, error) {
		n++
		name := []string{"B", "C"}[n-1]
		return []library.Copy{{User: name, File: library.File{Path: "a.mp3", Remote: `x\` + name + ".mp3", Size: 5}}}, nil
	}
	f := library.File{Path: "a.flac", Remote: `x\a.flac`}
	w := httptest.NewRecorder()
	fb.Play(w, httptest.NewRequest("GET", "/", nil), "A", f)
	t.Logf("1st: %s", w.Body.String())
	// B served bytes then died; its partial is gone (arrived false)
	p.failing["B"] = true
	w = httptest.NewRecorder()
	fb.Play(w, httptest.NewRequest("GET", "/", nil), "A", f)
	t.Logf("2nd: %d %s calls=%v", w.Code, w.Body.String(), p.calls)
}

func TestReviewHeadVsGet(t *testing.T) {
	p := &fake{failing: map[string]bool{}}
	fb := &fallback{player: p, find: func(ctx context.Context, f library.File, skip func(string) bool) ([]library.Copy, error) {
		return []library.Copy{{User: "B", File: library.File{Path: "a.mp3", Remote: `x\b.mp3`, Size: 5}}}, nil
	}}
	f := library.File{Path: "a.flac", Remote: `x\a.flac`, Size: 100}
	w := httptest.NewRecorder()
	fb.Play(w, httptest.NewRequest("HEAD", "/", nil), "A", f) // A accepted
	t.Logf("HEAD from %v", p.calls)
	p.failing["A"] = true
	w = httptest.NewRecorder()
	fb.Play(w, httptest.NewRequest("GET", "/", nil), "A", f)
	t.Logf("GET from %v %s", p.calls, w.Body.String())
}

func TestReviewCoolingNoneUnavailable(t *testing.T) {
	p := &fake{cool: map[string]bool{"A": true}}
	fb := &fallback{player: p}
	_, _, _, un := fb.Unavailable("A", library.File{Remote: "r"})
	t.Logf("cooling, never searched -> unavailable=%v", un)
}
