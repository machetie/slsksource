package library

import (
	"testing"
	"time"
)

func TestAddRecomputesLosslessAfterMerge(t *testing.T) {
	s := NewStore("")
	now := time.Now()
	var fl, mp []File
	for i := 0; i < 3; i++ {
		fl = append(fl, File{Path: "a/" + string(rune('a'+i)) + ".flac", Remote: "r\\" + string(rune('a'+i)) + ".flac", Size: 100})
	}
	for i := 0; i < 8; i++ {
		mp = append(mp, File{Path: "a/m" + string(rune('a'+i)) + ".mp3", Remote: "r\\m" + string(rune('a'+i)) + ".mp3", Size: 50})
	}
	s.Add([]Release{{ID: "x", User: "u", At: now, Files: fl, Lossless: true}}, now)
	list := []Release{{ID: "x", User: "u", At: now, Files: mp}}
	s.Add(list, now)
	got, ok := s.Get("x")
	if !ok || got.Lossless || list[0].Lossless {
		t.Fatalf("want not lossless after 3 FLAC + 8 MP3, got %+v ok=%v list=%v", got.Lossless, ok, list[0].Lossless)
	}
}

func TestCopiesSkipsZeroSize(t *testing.T) {
	s := NewStore("")
	now := time.Now()
	s.Add([]Release{{ID: "x", User: "u", At: now, Files: []File{{Path: "a/t.flac", Remote: "t.flac", Size: 0}}}}, now)
	if c := s.Copies("other", File{Path: "b/t.flac", Size: 0}, 5); len(c) != 0 {
		t.Fatalf("zero-size file matched: %v", c)
	}
}
