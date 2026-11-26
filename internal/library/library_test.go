package library

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/slskd"
)

func TestGroupNamesAndOrdersReleases(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	responses := []slskd.Response{
		{Username: "slow", HasFreeUploadSlot: false, UploadSpeed: 200_000, QueueLength: 40, Files: []slskd.File{
			{Filename: `@@abc\music\Metallica\Load (Remastered Deluxe Box Set)\Disc 6\03 Bitch (Rough Mix).flac`, Size: 44_000_000, BitDepth: 16},
			{Filename: `@@abc\music\Metallica\Load (Remastered Deluxe Box Set)\Disc 1\01 Ain't My Bitch.flac`, Size: 40_000_000, BitDepth: 16},
			{Filename: `@@abc\music\Metallica\Load (Remastered Deluxe Box Set)\cover.jpg`, Size: 100_000},
		}},
		{Username: "fast", HasFreeUploadSlot: true, UploadSpeed: 16_000_000, Files: []slskd.File{
			{Filename: `Music\Amani Amara\(2026) Mare\01-01. Mare.flac`, Size: 20_750_497, BitDepth: 24},
		}},
		{Username: "lossy", HasFreeUploadSlot: true, UploadSpeed: 30_000_000, Files: []slskd.File{
			{Filename: `mp3\Justice - Flower In A Hurricane\01 Flower In A Hurricane.mp3`, Size: 9_000_000, BitRate: 320},
		}},
	}
	got := Group(responses, false, 10, now)
	if len(got) != 3 {
		t.Fatalf("want 3 releases, got %d: %+v", len(got), got)
	}
	// Lossless from a fast, free uploader first. A lossy copy that can start now comes before a
	// lossless one behind a queue of 40: Ether ranks quality itself, this order only decides
	// what survives the limit.
	if got[0].User != "fast" || got[1].User != "lossy" || got[2].User != "slow" {
		t.Fatalf("order: %s, %s, %s", got[0].User, got[1].User, got[2].User)
	}
	if got[0].Name != "Amani Amara - Mare [FLAC]" {
		t.Errorf("name: %q", got[0].Name)
	}
	box := got[2]
	if box.Name != "Metallica - Load (Remastered Deluxe Box Set) [FLAC]" {
		t.Errorf("box set name: %q", box.Name)
	}
	if len(box.Files) != 2 || box.Files[0].Path != "Disc 1/01 Ain't My Bitch.flac" || box.Files[1].Path != "Disc 6/03 Bitch (Rough Mix).flac" {
		t.Errorf("disc folders belong to the album, in order, without the cover: %+v", box.Files)
	}
	if box.Size != 84_000_000 || !box.Lossless {
		t.Errorf("size %d lossless %t", box.Size, box.Lossless)
	}
	if got[1].Name != "Justice - Flower In A Hurricane [MP3]" {
		t.Errorf("a catch-all parent folder is not part of the name: %q", got[1].Name)
	}
	if only := Group(responses, true, 10, now); len(only) != 2 {
		t.Errorf("lossless only: want 2, got %d", len(only))
	}
	if one := Group(responses, false, 1, now); len(one) != 1 || one[0].User != "fast" {
		t.Errorf("limit keeps the best: %+v", one)
	}
	if again := Group(responses, false, 10, now); again[2].ID != box.ID || len(box.ID) != 24 {
		t.Errorf("a release keeps its id: %q then %q", box.ID, again[2].ID)
	}
}

func TestStoreRemembersAcrossRestartsAndForgetsOldReleases(t *testing.T) {
	p := filepath.Join(t.TempDir(), "releases.json")
	now := time.Unix(1_800_000_000, 0)
	s := NewStore(p)
	s.Add([]Release{{ID: "old", Name: "Old", At: now.Add(-20 * 24 * time.Hour)}, {ID: "new", Name: "New", At: now}}, now)
	s.Flush() // the state file is written in the background; Flush writes it now
	if _, ok := s.Get("old"); ok {
		t.Error("a release unused for 20 days is forgotten")
	}
	if r, ok := NewStore(p).Get("new"); !ok || r.Name != "New" {
		t.Errorf("a restart keeps releases: %+v %t", r, ok)
	}
}

func TestCopiesAreTheSameFileFromOtherUsers(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewStore("")
	f := File{Path: "Disc 6/03 Bitch (Rough Mix).flac", Remote: `m\Load\Disc 6\03 Bitch (Rough Mix).flac`, Size: 44_000_000}
	s.Add([]Release{
		{ID: "a", User: "first", At: now, Files: []File{f}},
		{ID: "b", User: "same", At: now, Files: []File{{Path: `03 Bitch (_Rough Mix_).flac`, Remote: `x\03 Bitch (_Rough Mix_).flac`, Size: 44_000_000}}},
		{ID: "c", User: "othersize", At: now, Files: []File{{Path: "03 Bitch (Rough Mix).flac", Remote: `y\03 Bitch (Rough Mix).flac`, Size: 77_000_000}}},
		{ID: "d", User: "othersong", At: now, Files: []File{{Path: "04 Other.flac", Remote: `z\04 Other.flac`, Size: 44_000_000}}},
	}, now)
	got := s.Copies("first", f, 3)
	if len(got) != 1 || got[0].User != "same" {
		t.Fatalf("only the same name and size from another user: %+v", got)
	}
}
