package main

import (
	"strings"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
)

// alice fails once, bob's copy takes over; then alice can be had again.
func pinSetup(t *testing.T) (*fakePlayer, *fallback, *time.Time) {
	p := &fakePlayer{works: map[string]bool{"bob": true}, transient: map[string]bool{}, done: map[string]bool{}}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	fb := newFB(p, fd)
	now := time.Unix(1_800_000_000, 0)
	fb.now = func() time.Time { return now }
	if w := do(fb, "", false); w.Code != 200 || !strings.Contains(w.Body.String(), "bob") {
		t.Fatalf("setup: %d %q", w.Code, w.Body.String())
	}
	return p, fb, &now
}

func TestTheFileItselfWinsAgainOnceItIsCompleteOnDisk(t *testing.T) {
	p, fb, _ := pinSetup(t)
	p.mu.Lock()
	p.works["alice"], p.done["alice"] = true, true
	p.mu.Unlock()
	delete(p.cooling, "alice")
	w := do(fb, "", false)
	if !strings.Contains(w.Body.String(), "from alice") {
		t.Errorf("the finished file is not used: %q", w.Body.String())
	}
}

func TestOneFailureDoesNotPinASubstituteForHours(t *testing.T) {
	p, fb, now := pinSetup(t)
	p.mu.Lock()
	p.works["alice"] = true
	p.mu.Unlock()
	*now = now.Add(2 * time.Minute)
	if w := do(fb, "", false); !strings.Contains(w.Body.String(), "from bob") {
		t.Errorf("within the pin the substitute answers: %q", w.Body.String())
	}
	*now = now.Add(10 * time.Minute)
	if w := do(fb, "", false); !strings.Contains(w.Body.String(), "from alice") {
		t.Errorf("after the pin the file itself is asked again: %q", w.Body.String())
	}
}

func TestASeekIsNotAnsweredFromACopyOfAnotherSize(t *testing.T) {
	p, fb, now := pinSetup(t)
	fb.mu.Lock()
	for _, e := range fb.subs {
		e.file.Size = 10 // the chosen copy is not the size Ether was told
	}
	fb.mu.Unlock()
	*now = now.Add(time.Minute) // outside the guard window
	before := p.tried()
	w := do(fb, "bytes=50-", false)
	if strings.Contains(w.Body.String(), "from bob") {
		t.Errorf("a seek was answered from a copy of another size: %d %q", w.Code, w.Body.String())
	}
	if w.Code == 200 || w.Code == 206 {
		// served from the file itself, which is fine only when it is the original
		if !strings.Contains(w.Body.String(), "from alice") {
			t.Errorf("%d %q", w.Code, w.Body.String())
		}
	}
	_ = before
}
