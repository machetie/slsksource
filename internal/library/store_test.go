package library

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/slskd"
)

func remotes(fs []File) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Remote)
	}
	return out
}

func buildFolder(t *testing.T, names ...string) []Release {
	t.Helper()
	var fs []slskd.File
	for _, n := range names {
		fs = append(fs, sf(`M\Alb\`+n))
	}
	got := Build([]slskd.Response{{Username: "u", Files: fs}}, Options{Query: "alb", Now: now})
	if len(got) != 1 {
		t.Fatalf("want one release, got %d", len(got))
	}
	return got
}

func TestFileIndexesOfAStoredReleaseNeverChange(t *testing.T) {
	s := NewStore("")
	a := buildFolder(t, "01 A.flac", "02 B.flac")
	s.Add(a, now)
	listed := remotes(a[0].Files)

	// Same folder, other files and another order: index 0 and 1 still are what was listed.
	b := buildFolder(t, "03 C.flac", "02 B.flac")
	if a[0].ID != b[0].ID {
		t.Fatal("the same folder has the same id")
	}
	s.Add(b, now)
	got, _ := s.Get(a[0].ID)
	if r := remotes(got.Files); len(r) != 3 || r[0] != listed[0] || r[1] != listed[1] || !strings.HasSuffix(r[2], "03 C.flac") {
		t.Fatalf("listed %q, now %q", listed, r)
	}
	// What the second search answers agrees with what is stored.
	if fmt.Sprint(remotes(b[0].Files)) != fmt.Sprint(remotes(got.Files)) || b[0].Size != got.Size {
		t.Errorf("answer %q (size %d), stored %q (size %d)", remotes(b[0].Files), b[0].Size, remotes(got.Files), got.Size)
	}

	// A smaller later answer removes nothing.
	c := buildFolder(t, "02 B.flac")
	s.Add(c, now)
	got, _ = s.Get(a[0].ID)
	if len(got.Files) != 3 || got.Files[1].Remote != listed[1] {
		t.Errorf("a subset removed files: %q", remotes(got.Files))
	}
}

func TestAFileSeenAgainTakesNewAttributesAtTheSameIndex(t *testing.T) {
	s := NewStore("")
	s.Add([]Release{{ID: "r", Name: "Old", At: now, Files: []File{{Path: "a.flac", Remote: `x\a.flac`, Size: 1}, {Path: "b.flac", Remote: `x\b.flac`, Size: 2}}}}, now)
	later := now.Add(time.Hour)
	s.Add([]Release{{ID: "r", Name: "New", At: later, Files: []File{{Path: "b.flac", Remote: `x\b.flac`, Size: 2, BitRate: 900, Length: 200}, {Path: "a.flac", Remote: `x\a.flac`, Size: 1}}}}, later)
	r, _ := s.Get("r")
	if r.Name != "New" || !r.At.Equal(later) {
		t.Errorf("other fields take the new values: %+v", r)
	}
	if r.Files[0].Remote != `x\a.flac` || r.Files[1].Remote != `x\b.flac` || r.Files[1].BitRate != 900 || r.Size != 3 {
		t.Errorf("%+v size %d", r.Files, r.Size)
	}
}

func TestConcurrentAddsGetsAndFlushesKeepIndexes(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "r.json"))
	var seenMu sync.Mutex
	seen := map[string][]string{}
	check := func(id string, got []string) {
		seenMu.Lock()
		defer seenMu.Unlock()
		prev := seen[id]
		if len(got) < len(prev) {
			t.Errorf("%s shrank: %q then %q", id, prev, got)
			return
		}
		for i := range prev {
			if prev[i] != got[i] {
				t.Errorf("%s index %d: %q then %q", id, i, prev[i], got[i])
			}
		}
		seen[id] = got
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for j := 0; j < 60; j++ {
				var names []string
				for k := 0; k < 4; k++ {
					names = append(names, fmt.Sprintf("%02d T.flac", (j*3+g*5+k*7)%12))
				}
				list := buildFolder(t, names...)
				s.Add(list, now)
				got, ok := s.Get(list[0].ID)
				if !ok {
					t.Errorf("lost %s", list[0].ID)
					return
				}
				check(list[0].ID, remotes(got.Files))
				s.Len()
				s.Copies("z", got.Files[0], 3)
				if j%20 == 0 {
					s.Flush()
				}
			}
		}(g)
	}
	wg.Wait()
	s.Flush()
}

func TestTheStoreHoldsAtMostItsCapAndDropsTheLeastRecentlyUsedFirst(t *testing.T) {
	s := NewStore("")
	s.Max = 3
	s.Add([]Release{{ID: "a", At: now}, {ID: "b", At: now}, {ID: "c", At: now}}, now)
	if _, ok := s.Get("a"); !ok { // a is used again: b is now the least recently used
		t.Fatal("a missing")
	}
	s.Add([]Release{{ID: "d", At: now}}, now)
	if s.Len() != 3 {
		t.Fatalf("len %d", s.Len())
	}
	if _, ok := s.Get("b"); ok {
		t.Error("b was the least recently used and stays")
	}
	for _, id := range []string{"a", "c", "d"} {
		if _, ok := s.Get(id); !ok {
			t.Errorf("%s evicted", id)
		}
	}

	big := NewStore("")
	var list []Release
	for i := 0; i < DefaultMaxEntries+100; i++ {
		list = append(list, Release{ID: fmt.Sprint("r", i), At: now.Add(time.Duration(i) * time.Second)})
	}
	big.Add(list, now.Add(time.Hour))
	if big.Len() != DefaultMaxEntries {
		t.Errorf("cap: %d", big.Len())
	}
	if _, ok := big.Get("r0"); ok {
		t.Error("the oldest stays")
	}
	if _, ok := big.Get("r5099"); !ok {
		t.Error("the newest is gone")
	}
}

func TestTheCapDropsOlderReleasesBeforeOnesEtherMayStillUse(t *testing.T) {
	s := NewStore("")
	s.Max = 2
	s.Add([]Release{{ID: "week", At: now.Add(-7 * 24 * time.Hour)}, {ID: "hour", At: now.Add(-time.Hour)}, {ID: "fresh", At: now}}, now)
	if _, ok := s.Get("week"); ok {
		t.Error("the week-old release outlived younger ones")
	}
	if s.Len() != 2 {
		t.Errorf("len %d", s.Len())
	}
}

func TestReadingAReleaseKeepsItFromAging(t *testing.T) {
	clock := now
	s := NewStore("")
	s.Now = func() time.Time { return clock }
	s.Add([]Release{{ID: "used", At: now}, {ID: "idle", At: now}}, now)
	clock = now.Add(13 * 24 * time.Hour)
	if _, ok := s.Get("used"); !ok {
		t.Fatal("gone early")
	}
	s.Add([]Release{{ID: "other", At: clock}}, clock.Add(2*24*time.Hour))
	if _, ok := s.Get("used"); !ok {
		t.Error("a release read two days ago was forgotten after 15 days")
	}
	if _, ok := s.Get("idle"); ok {
		t.Error("an unread release outlived the keep time")
	}
}

func TestACopyThatIsUsedCountsAsUsed(t *testing.T) {
	s := NewStore("")
	s.Max = 2
	f := File{Path: "x.flac", Remote: `m\x.flac`, Size: 9}
	s.Add([]Release{{ID: "a", User: "a", At: now, Files: []File{f}}, {ID: "b", User: "b", At: now}}, now)
	if got := s.Copies("zzz", f, 3); len(got) != 1 {
		t.Fatalf("copies: %+v", got)
	}
	s.Add([]Release{{ID: "c", User: "c", At: now}}, now)
	if _, ok := s.Get("a"); !ok {
		t.Error("the release that gave a copy was evicted before an idle one")
	}
}

func TestAStateFileOfTheDeployedVersionLoadsAndKeepsItsIndexes(t *testing.T) {
	// Written by the version before this one: json.Marshal of the releases sorted by id, no
	// audio attributes, no bit depth.
	p := filepath.Join(t.TempDir(), "releases.json")
	old := `[{"id":"aaa","name":"A - One [FLAC]","user":"u1","dir":"A\\One","files":[{"path":"01 x.flac","remote":"A\\One\\01 x.flac","size":10},{"path":"02 y.flac","remote":"A\\One\\02 y.flac","size":20}],"size":30,"lossless":true,"at":"2026-11-20T10:00:00Z"},` +
		`{"id":"bbb","name":"B - Two [MP3]","user":"u2","dir":"B\\Two","files":[{"path":"1.mp3","remote":"B\\Two\\1.mp3","size":5,"bitRate":320,"length":200}],"size":5,"lossless":false,"at":"2026-11-21T10:00:00Z"}]`
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewStore(p)
	if s.Len() != 2 {
		t.Fatalf("len %d", s.Len())
	}
	r, _ := s.Get("aaa")
	if r.Name != "A - One [FLAC]" || len(r.Files) != 2 || r.Files[1].Remote != `A\One\02 y.flac` || !r.Lossless {
		t.Errorf("%+v", r)
	}
	// A later answer for a stored release appends to it.
	later := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	s.Add([]Release{{ID: "aaa", Name: "A - One [FLAC]", At: later, Files: []File{{Path: "00 w.flac", Remote: `A\One\00 w.flac`, Size: 1}, {Path: "02 y.flac", Remote: `A\One\02 y.flac`, Size: 20}}}}, later)
	s.Flush()
	r, _ = NewStore(p).Get("aaa")
	if got := remotes(r.Files); len(got) != 3 || got[0] != `A\One\01 x.flac` || got[1] != `A\One\02 y.flac` || got[2] != `A\One\00 w.flac` {
		t.Errorf("after the merge and a restart: %q", got)
	}
}

func TestTheStateFileIsWrittenWholeAndLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "releases.json")
	s := NewStore(p)
	s.Add([]Release{{ID: "a", At: now}}, now)
	s.Flush()
	s.Add([]Release{{ID: "b", At: now}}, now)
	s.Flush()
	if ents, _ := os.ReadDir(dir); len(ents) != 1 || ents[0].Name() != "releases.json" {
		t.Errorf("leftovers: %v", ents)
	}
	if NewStore(p).Len() != 2 {
		t.Error("state file incomplete")
	}
	// Flush with nothing new writes nothing.
	before, _ := os.Stat(p)
	time.Sleep(10 * time.Millisecond)
	s.Flush()
	if after, _ := os.Stat(p); !after.ModTime().Equal(before.ModTime()) {
		t.Error("an unchanged store was written again")
	}
}

func TestManyAddsAreCoalescedIntoFewWrites(t *testing.T) {
	p := filepath.Join(t.TempDir(), "releases.json")
	s := NewStore(p)
	for i := 0; i < 200; i++ {
		s.Add([]Release{{ID: fmt.Sprint("r", i), At: now}}, now)
	}
	s.Flush()
	s.mu.Lock()
	n := s.writes
	s.mu.Unlock()
	if n > 4 {
		t.Errorf("%d writes for 200 adds", n)
	}
	if NewStore(p).Len() != 200 {
		t.Error("the final flush lost releases")
	}
}

func TestGetIsNotBlockedWhileTheStateFileIsWritten(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "releases.json"))
	var list []Release
	for i := 0; i < 3000; i++ {
		r := Release{ID: fmt.Sprint("r", i), User: "u", At: now}
		for j := 0; j < 40; j++ {
			r.Files = append(r.Files, File{Path: fmt.Sprintf("%02d some track name here.flac", j), Remote: fmt.Sprintf(`Music\Some Artist\Album %d\%02d some track name here.flac`, i, j), Size: 1})
		}
		list = append(list, r)
	}
	s.Add(list, now)
	s.Flush()

	done := make(chan time.Duration)
	go func() {
		t0 := time.Now()
		s.Add([]Release{{ID: "extra", At: now}}, now)
		s.Flush()
		done <- time.Since(t0)
	}()
	var worst time.Duration
	var took time.Duration
	for polling := true; polling; {
		select {
		case took = <-done:
			polling = false
		default:
			t0 := time.Now()
			s.Get("r1")
			worst = max(worst, time.Since(t0))
			time.Sleep(time.Millisecond)
		}
	}
	t.Logf("Add and Flush took %v, the slowest Get %v", took, worst)
	if worst > 150*time.Millisecond {
		t.Errorf("a Get waited %v for a write of %v", worst, took)
	}
}
