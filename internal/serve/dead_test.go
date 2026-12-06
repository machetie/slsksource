package serve

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
)

func otherFile() library.File {
	f := track
	f.Path = `04 Other.flac`
	f.Remote = `@@abcde\music\Metallica\04 Other.flac`
	return f
}

var refused = errors.New("slskd answered 500: failed to connect to user")

// A peer that sent nothing for one file is dead for that file only.
func TestDeadIsPerPeerAndFile(t *testing.T) {
	s, d, _, _, _ := scriptedServer(t, refused, nil)
	ctx := context.Background()
	if err := s.Start(ctx, "peer", track); err == nil {
		t.Fatal("the first file should fail")
	}
	if !s.Dead("peer", track) {
		t.Fatal("peer should be dead for the file it failed")
	}
	if s.Dead("peer", otherFile()) {
		t.Fatal("peer must not be dead for another file")
	}
	if err := s.Start(ctx, "peer", otherFile()); err != nil {
		t.Fatalf("another file of the same peer is asked: %v", err)
	}
	if n := d.count(); n != 2 {
		t.Errorf("downloads %d, want 2", n)
	}
	// Bytes arriving clear the mark.
	s.succeeded("peer", track)
	if s.Dead("peer", track) {
		t.Error("succeeded must clear the mark of the source in use")
	}
}

func TestChooseSkipsDeadSourcesFirst(t *testing.T) {
	s, _, clk, _, _ := scriptedServer(t)
	p := &play{sources: []Source{{"a", track}, {"b", track}, {"c", track}}, tried: map[string]bool{"a": true}}
	s.mu.Lock()
	s.markDead(Source{"b", track})
	if !p.choose(clk.Now(), s.deadNow(clk.Now())) || p.sources[p.idx].User != "c" {
		t.Errorf("chose %q, want c (b is dead)", p.sources[p.idx].User)
	}
	// With only the dead one left it is still asked, so that the pass ends.
	p.tried["c"] = true
	if !p.choose(clk.Now(), s.deadNow(clk.Now())) || p.sources[p.idx].User != "b" {
		t.Errorf("chose %q, want b when nobody else is left", p.sources[p.idx].User)
	}
	if i := (&play{sources: p.sources}).pickSide(clk.Now(), s.deadNow(clk.Now())); i != 2 {
		t.Errorf("pickSide %d, want 2 (a, then c; b is dead)", i)
	}
	s.mu.Unlock()
}

// A copy that has not failed is asked even while the play cools down.
func TestCoolingNeverBlocksAnUntriedAlternate(t *testing.T) {
	s, d, _, _, _ := scriptedServer(t, refused, refused, nil)
	s.Alternates = func(user string, f library.File) []Source { return []Source{{User: "alt", File: f}} }
	ctx := context.Background()
	if err := s.Start(ctx, "peer", track); err == nil {
		t.Fatal("both refused: Start should fail")
	}
	var cool *CoolingError
	if err := s.Start(ctx, "peer", track); !errors.As(err, &cool) {
		t.Fatalf("every source is dead: want the cool-down answer, got %v", err)
	}
	// A third copy turns up (a rescue search, say).
	s.mu.Lock()
	p := s.state("peer", track)
	p.sources = append(p.sources, Source{User: "fresh", File: track})
	s.mu.Unlock()
	if why, ok := s.Cooling("peer", track); ok {
		t.Fatalf("Cooling must be false with a fresh source, got %q", why)
	}
	if err := s.Start(ctx, "peer", track); err != nil {
		t.Fatalf("the fresh copy should be asked: %v", err)
	}
	d.mu.Lock()
	last := d.asked[len(d.asked)-1]
	d.mu.Unlock()
	if last != "fresh" {
		t.Errorf("asked %q, want fresh", last)
	}
}

func TestDeadExpiresAfterTTL(t *testing.T) {
	s, _, clk, _, _ := scriptedServer(t, refused)
	if err := s.Start(context.Background(), "peer", track); err == nil {
		t.Fatal("should fail")
	}
	clk.Advance(deadFor - time.Second)
	if !s.Dead("peer", track) {
		t.Error("still dead just before the TTL")
	}
	clk.Advance(2 * time.Second)
	if s.Dead("peer", track) {
		t.Error("the mark should have expired")
	}
}

func TestAllDeadStillCoolsDown(t *testing.T) {
	s, d, clk, _, _ := scriptedServer(t, refused)
	s.Alternates = func(user string, f library.File) []Source { return []Source{{User: "alt", File: f}} }
	ctx := context.Background()
	if err := s.Start(ctx, "peer", track); err == nil {
		t.Fatal("should fail")
	}
	n := d.count()
	for i := 0; i < 3; i++ {
		var cool *CoolingError
		if err := s.Start(ctx, "peer", track); !errors.As(err, &cool) {
			t.Fatalf("want the cool-down answer, got %v", err)
		}
	}
	if d.count() != n {
		t.Error("a cooling file must not be asked for again")
	}
	if got := cooldown(s, clk); got != time.Minute {
		t.Errorf("cool-down %s, want 1m", got)
	}
	if _, ok := s.Cooling("peer", track); !ok {
		t.Error("Cooling should be true while every source is dead")
	}
}
