package search

import (
	"context"
	"errors"

	"github.com/machetie/slsksource/internal/library"
)

// Test helpers: the production code reaches the same logic through
// AlternatesStrict and prepare(...).same, so these wrappers live here.

func hasAny(ws []string, any ...string) bool {
	for _, w := range ws {
		for _, a := range any {
			if w == a {
				return true
			}
		}
	}
	return false
}

// SameSong is whether the remote file cand (length in seconds, 0 unknown) is
// another copy of the song in f, whatever its format or size.
func SameSong(f library.File, cand string, length int) bool {
	return SameSongBy(artistsOf(f), f, cand, length)
}

// SameSongBy is SameSong for a caller that knows the artist.
func SameSongBy(artists []string, f library.File, cand string, length int) bool {
	p := prepare(artists, f)
	return p != nil && p.same(cand, length)
}

// Alternates is AlternatesOf with the artist read from f alone.
func (s *Searcher) Alternates(ctx context.Context, f library.File, skip func(user string) bool) ([]library.Copy, error) {
	got, err := s.alternates(ctx, artistsOf(f), f, skip)
	if errors.Is(err, ErrNoQuery) {
		return nil, nil
	}
	return got, err
}

// AlternatesOf is AlternatesStrict with ErrNoQuery answered as no copies.
func (s *Searcher) AlternatesOf(ctx context.Context, release string, f library.File, skip func(user string) bool) ([]library.Copy, error) {
	got, err := s.alternatesOf(ctx, release, f, skip)
	if errors.Is(err, ErrNoQuery) {
		return nil, nil
	}
	return got, err
}
