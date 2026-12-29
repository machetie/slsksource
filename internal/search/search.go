// Package search answers Ether's category searches from Soulseek. A search
// there takes seconds and Ether waits about three for the route, so the first
// answer is whatever has been collected by then (FirstAnswer) while the
// search runs on in the background; the same query asked again within the
// cache time is answered from the same growing result and never starts a
// second Soulseek search.
package search

import (
	"context"
	"errors"
	"log"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// Defaults of the timing and budget settings.
const (
	DefaultFirstAnswer = 2500 * time.Millisecond
	DefaultWait        = 6 * time.Second
	DefaultQuiet       = 5 * time.Second
	DefaultFresh       = 2 * time.Minute
	DefaultBudget      = 24
	DefaultWindow      = 220 * time.Second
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
	// FirstAnswer is how long a request waits for the search before it answers
	// with what has been collected (0: 2.5 s; Ether waits about 3 s).
	FirstAnswer time.Duration
	// Wait bounds one Soulseek search, which goes on after the first answer
	// (0: 6 s).
	Wait time.Duration
	// Quiet is how long slskd waits without a new response before it calls
	// the search complete (0: 5 s).
	Quiet time.Duration
	// Fresh is how long the result of a query is kept and reused (0: 2 min).
	Fresh time.Duration
	Now   func() time.Time

	// Budget is how many Soulseek searches may start within Window (0: 24 in
	// 220 s). The Soulseek server bans an account that searches too often,
	// for a long while and without saying so. Only searches that reach slskd
	// count; a repeat answered from the cache is free.
	Budget int
	Window time.Duration

	mu      sync.Mutex
	entries map[string]*entry
	started []time.Time
	stems   map[string]stemAnswers

	// down is set while slskd is known to be logged out of Soulseek: until
	// downUntil a new search fails at once with downErr instead of asking
	// slskd (and taking budget) again. A search that succeeds clears it.
	down      bool
	downUntil time.Time
	downErr   error
}

// notConnectedFor is how long a "slskd is not connected" answer is believed;
// the first search after it asks slskd again.
const notConnectedFor = 5 * time.Second

// ErrTooManySearches is returned instead of an empty answer when the search
// budget is spent: an empty answer would be remembered as "nobody has it".
var ErrTooManySearches = errors.New("too many Soulseek searches in a short while; try again in a few minutes")

// take reserves up to want searches from the budget and returns their slots,
// which refund takes back.
func (s *Searcher) take(want int) []time.Time {
	budget, window := s.Budget, s.Window
	if budget <= 0 {
		budget = DefaultBudget
	}
	if window <= 0 {
		window = DefaultWindow
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.started[:0]
	for _, t := range s.started {
		if now.Sub(t) < window {
			kept = append(kept, t)
		}
	}
	s.started = kept
	got := min(want, budget-len(s.started))
	if got < 0 {
		got = 0
	}
	slots := make([]time.Time, got)
	for i := range slots {
		slots[i] = now
		s.started = append(s.started, now)
	}
	return slots
}

// RetryAfter is how long until the budget has room for a search again (0: now).
func (s *Searcher) RetryAfter() time.Duration {
	budget, window := s.Budget, s.Window
	if budget <= 0 {
		budget = DefaultBudget
	}
	if window <= 0 {
		window = DefaultWindow
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	var live []time.Time
	for _, t := range s.started {
		if now.Sub(t) < window {
			live = append(live, t)
		}
	}
	if len(live) < budget {
		return 0
	}
	slices.SortFunc(live, time.Time.Compare)
	return live[len(live)-budget].Add(window).Sub(now)
}

// refund gives back the slot of a search that never reached Soulseek (a slot
// that has already left the window is not there to give back).
func (s *Searcher) refund(slot time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.started {
		if t.Equal(slot) {
			s.started = append(s.started[:i], s.started[i+1:]...)
			return
		}
	}
}

// refundIfNotStarted gives the slot back when slskd did not accept the search,
// whatever the reason; a search it accepted is never given back, even if a
// later call for it failed. It also keeps track of slskd being logged out.
func (s *Searcher) refundIfNotStarted(slot time.Time, err error) {
	if errors.Is(err, slskd.ErrNotStarted) {
		s.refund(slot)
	}
	s.noteResult(err)
}

// noteResult remembers that slskd is logged out of Soulseek, or that it is
// not any more, and logs each change once.
func (s *Searcher) noteResult(err error) {
	switch {
	case errors.Is(err, slskd.ErrNotConnected):
		s.mu.Lock()
		was := s.down
		s.down, s.downUntil, s.downErr = true, s.now().Add(notConnectedFor), err
		s.mu.Unlock()
		if !was {
			log.Printf("slsksource: slskd is not connected to Soulseek, searches fail until it is: %v", err)
		}
	case err == nil:
		s.mu.Lock()
		was := s.down
		s.down, s.downErr = false, nil
		s.mu.Unlock()
		if was {
			log.Printf("slsksource: slskd is connected to Soulseek again")
		}
	}
}

// notConnected is the error to answer at once while slskd is known to be
// logged out, nil when slskd should be asked.
func (s *Searcher) notConnected() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down && s.now().Before(s.downUntil) {
		return s.downErr
	}
	return nil
}

// entry is the result of one query: it grows while its searches finish.
type entry struct {
	at   time.Time
	done chan struct{}

	mu       sync.Mutex
	results  [][]slskd.Response
	errs     []error
	releases []library.Release
	err      error
	finished bool
}

func (e *entry) snapshot() []library.Release {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.releases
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
func Normalize(q string) string { return library.Normalize(q) }

// Words that say which edition a release is, not what it is called.
var editionWords = map[string]bool{
	"remix": true, "remixes": true, "remixed": true, "remaster": true, "remastered": true, "deluxe": true,
	"edition": true, "version": true, "expanded": true, "anniversary": true, "bonus": true, "single": true,
	"ep": true, "explicit": true, "clean": true, "reissue": true, "special": true, "super": true,
}

var (
	bracketed = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]|\{[^}]*\}`)
	credit    = regexp.MustCompile(`(?i)(^|\s)(feat\.?|ft\.?|featuring|w/)(\s|$).*$`)
)

// wide is a normalized query without repeated words and edition words; "" when
// that leaves fewer than two words or changes nothing.
func wide(norm string) string {
	seen := map[string]bool{}
	var kept []string
	for _, w := range strings.Fields(norm) {
		if seen[w] || editionWords[w] {
			continue
		}
		seen[w] = true
		kept = append(kept, w)
	}
	if w := strings.Join(kept, " "); len(kept) >= 2 && w != norm {
		return w
	}
	return ""
}

// withoutExtras is the query without bracketed text and without "feat.",
// "ft.", "featuring" and "w/" credits (and what follows them). A "with" credit
// is only recognised in brackets, where it goes with them: outside brackets
// it is as likely part of a title.
func withoutExtras(raw string) string {
	s := bracketed.ReplaceAllString(raw, " ")
	return credit.ReplaceAllString(s, " ")
}

// asciiFold maps Latin letters that carry marks (or are written with a stroke
// or as a ligature) to their plain form.
var asciiFold = map[rune]string{
	'\u00c0': "A",
	'\u00c1': "A",
	'\u00c2': "A",
	'\u00c3': "A",
	'\u00c4': "A",
	'\u00c5': "A",
	'\u00c6': "AE",
	'\u00c7': "C",
	'\u00c8': "E",
	'\u00c9': "E",
	'\u00ca': "E",
	'\u00cb': "E",
	'\u00cc': "I",
	'\u00cd': "I",
	'\u00ce': "I",
	'\u00cf': "I",
	'\u00d0': "D",
	'\u00d1': "N",
	'\u00d2': "O",
	'\u00d3': "O",
	'\u00d4': "O",
	'\u00d5': "O",
	'\u00d6': "O",
	'\u00d8': "O",
	'\u00d9': "U",
	'\u00da': "U",
	'\u00db': "U",
	'\u00dc': "U",
	'\u00dd': "Y",
	'\u00de': "TH",
	'\u00df': "ss",
	'\u00e0': "a",
	'\u00e1': "a",
	'\u00e2': "a",
	'\u00e3': "a",
	'\u00e4': "a",
	'\u00e5': "a",
	'\u00e6': "ae",
	'\u00e7': "c",
	'\u00e8': "e",
	'\u00e9': "e",
	'\u00ea': "e",
	'\u00eb': "e",
	'\u00ec': "i",
	'\u00ed': "i",
	'\u00ee': "i",
	'\u00ef': "i",
	'\u00f0': "d",
	'\u00f1': "n",
	'\u00f2': "o",
	'\u00f3': "o",
	'\u00f4': "o",
	'\u00f5': "o",
	'\u00f6': "o",
	'\u00f8': "o",
	'\u00f9': "u",
	'\u00fa': "u",
	'\u00fb': "u",
	'\u00fc': "u",
	'\u00fd': "y",
	'\u00fe': "th",
	'\u00ff': "y",
	'\u0100': "A",
	'\u0101': "a",
	'\u0102': "A",
	'\u0103': "a",
	'\u0104': "A",
	'\u0105': "a",
	'\u0106': "C",
	'\u0107': "c",
	'\u0108': "C",
	'\u0109': "c",
	'\u010a': "C",
	'\u010b': "c",
	'\u010c': "C",
	'\u010d': "c",
	'\u010e': "D",
	'\u010f': "d",
	'\u0110': "D",
	'\u0111': "d",
	'\u0112': "E",
	'\u0113': "e",
	'\u0114': "E",
	'\u0115': "e",
	'\u0116': "E",
	'\u0117': "e",
	'\u0118': "E",
	'\u0119': "e",
	'\u011a': "E",
	'\u011b': "e",
	'\u011c': "G",
	'\u011d': "g",
	'\u011e': "G",
	'\u011f': "g",
	'\u0120': "G",
	'\u0121': "g",
	'\u0122': "G",
	'\u0123': "g",
	'\u0124': "H",
	'\u0125': "h",
	'\u0126': "H",
	'\u0127': "h",
	'\u0128': "I",
	'\u0129': "i",
	'\u012a': "I",
	'\u012b': "i",
	'\u012c': "I",
	'\u012d': "i",
	'\u012e': "I",
	'\u012f': "i",
	'\u0130': "I",
	'\u0131': "i",
	'\u0134': "J",
	'\u0135': "j",
	'\u0136': "K",
	'\u0137': "k",
	'\u0139': "L",
	'\u013a': "l",
	'\u013b': "L",
	'\u013c': "l",
	'\u013d': "L",
	'\u013e': "l",
	'\u0141': "L",
	'\u0142': "l",
	'\u0143': "N",
	'\u0144': "n",
	'\u0145': "N",
	'\u0146': "n",
	'\u0147': "N",
	'\u0148': "n",
	'\u014c': "O",
	'\u014d': "o",
	'\u014e': "O",
	'\u014f': "o",
	'\u0150': "O",
	'\u0151': "o",
	'\u0152': "OE",
	'\u0153': "oe",
	'\u0154': "R",
	'\u0155': "r",
	'\u0156': "R",
	'\u0157': "r",
	'\u0158': "R",
	'\u0159': "r",
	'\u015a': "S",
	'\u015b': "s",
	'\u015c': "S",
	'\u015d': "s",
	'\u015e': "S",
	'\u015f': "s",
	'\u0160': "S",
	'\u0161': "s",
	'\u0162': "T",
	'\u0163': "t",
	'\u0164': "T",
	'\u0165': "t",
	'\u0168': "U",
	'\u0169': "u",
	'\u016a': "U",
	'\u016b': "u",
	'\u016c': "U",
	'\u016d': "u",
	'\u016e': "U",
	'\u016f': "u",
	'\u0170': "U",
	'\u0171': "u",
	'\u0172': "U",
	'\u0173': "u",
	'\u0174': "W",
	'\u0175': "w",
	'\u0176': "Y",
	'\u0177': "y",
	'\u0178': "Y",
	'\u0179': "Z",
	'\u017a': "z",
	'\u017b': "Z",
	'\u017c': "z",
	'\u017d': "Z",
	'\u017e': "z",
	'\u01a0': "O",
	'\u01a1': "o",
	'\u01af': "U",
	'\u01b0': "u",
	'\u01cd': "A",
	'\u01ce': "a",
	'\u01cf': "I",
	'\u01d0': "i",
	'\u01d1': "O",
	'\u01d2': "o",
	'\u01d3': "U",
	'\u01d4': "u",
	'\u01d5': "U",
	'\u01d6': "u",
	'\u01d7': "U",
	'\u01d8': "u",
	'\u01d9': "U",
	'\u01da': "u",
	'\u01db': "U",
	'\u01dc': "u",
	'\u01de': "A",
	'\u01df': "a",
	'\u01e0': "A",
	'\u01e1': "a",
	'\u01e6': "G",
	'\u01e7': "g",
	'\u01e8': "K",
	'\u01e9': "k",
	'\u01ea': "O",
	'\u01eb': "o",
	'\u01ec': "O",
	'\u01ed': "o",
	'\u01f0': "j",
	'\u01f4': "G",
	'\u01f5': "g",
	'\u01f8': "N",
	'\u01f9': "n",
	'\u01fa': "A",
	'\u01fb': "a",
	'\u0200': "A",
	'\u0201': "a",
	'\u0202': "A",
	'\u0203': "a",
	'\u0204': "E",
	'\u0205': "e",
	'\u0206': "E",
	'\u0207': "e",
	'\u0208': "I",
	'\u0209': "i",
	'\u020a': "I",
	'\u020b': "i",
	'\u020c': "O",
	'\u020d': "o",
	'\u020e': "O",
	'\u020f': "o",
	'\u0210': "R",
	'\u0211': "r",
	'\u0212': "R",
	'\u0213': "r",
	'\u0214': "U",
	'\u0215': "u",
	'\u0216': "U",
	'\u0217': "u",
	'\u0218': "S",
	'\u0219': "s",
	'\u021a': "T",
	'\u021b': "t",
	'\u021e': "H",
	'\u021f': "h",
	'\u0226': "A",
	'\u0227': "a",
	'\u0228': "E",
	'\u0229': "e",
	'\u022a': "O",
	'\u022b': "o",
	'\u022c': "O",
	'\u022d': "o",
	'\u022e': "O",
	'\u022f': "o",
	'\u0230': "O",
	'\u0231': "o",
	'\u0232': "Y",
	'\u0233': "y",
	'\u1e00': "A",
	'\u1e01': "a",
	'\u1e02': "B",
	'\u1e03': "b",
	'\u1e04': "B",
	'\u1e05': "b",
	'\u1e06': "B",
	'\u1e07': "b",
	'\u1e08': "C",
	'\u1e09': "c",
	'\u1e0a': "D",
	'\u1e0b': "d",
	'\u1e0c': "D",
	'\u1e0d': "d",
	'\u1e0e': "D",
	'\u1e0f': "d",
	'\u1e10': "D",
	'\u1e11': "d",
	'\u1e12': "D",
	'\u1e13': "d",
	'\u1e14': "E",
	'\u1e15': "e",
	'\u1e16': "E",
	'\u1e17': "e",
	'\u1e18': "E",
	'\u1e19': "e",
	'\u1e1a': "E",
	'\u1e1b': "e",
	'\u1e1c': "E",
	'\u1e1d': "e",
	'\u1e1e': "F",
	'\u1e1f': "f",
	'\u1e20': "G",
	'\u1e21': "g",
	'\u1e22': "H",
	'\u1e23': "h",
	'\u1e24': "H",
	'\u1e25': "h",
	'\u1e26': "H",
	'\u1e27': "h",
	'\u1e28': "H",
	'\u1e29': "h",
	'\u1e2a': "H",
	'\u1e2b': "h",
	'\u1e2c': "I",
	'\u1e2d': "i",
	'\u1e2e': "I",
	'\u1e2f': "i",
	'\u1e30': "K",
	'\u1e31': "k",
	'\u1e32': "K",
	'\u1e33': "k",
	'\u1e34': "K",
	'\u1e35': "k",
	'\u1e36': "L",
	'\u1e37': "l",
	'\u1e38': "L",
	'\u1e39': "l",
	'\u1e3a': "L",
	'\u1e3b': "l",
	'\u1e3c': "L",
	'\u1e3d': "l",
	'\u1e3e': "M",
	'\u1e3f': "m",
	'\u1e40': "M",
	'\u1e41': "m",
	'\u1e42': "M",
	'\u1e43': "m",
	'\u1e44': "N",
	'\u1e45': "n",
	'\u1e46': "N",
	'\u1e47': "n",
	'\u1e48': "N",
	'\u1e49': "n",
	'\u1e4a': "N",
	'\u1e4b': "n",
	'\u1e4c': "O",
	'\u1e4d': "o",
	'\u1e4e': "O",
	'\u1e4f': "o",
	'\u1e50': "O",
	'\u1e51': "o",
	'\u1e52': "O",
	'\u1e53': "o",
	'\u1e54': "P",
	'\u1e55': "p",
	'\u1e56': "P",
	'\u1e57': "p",
	'\u1e58': "R",
	'\u1e59': "r",
	'\u1e5a': "R",
	'\u1e5b': "r",
	'\u1e5c': "R",
	'\u1e5d': "r",
	'\u1e5e': "R",
	'\u1e5f': "r",
	'\u1e60': "S",
	'\u1e61': "s",
	'\u1e62': "S",
	'\u1e63': "s",
	'\u1e64': "S",
	'\u1e65': "s",
	'\u1e66': "S",
	'\u1e67': "s",
	'\u1e68': "S",
	'\u1e69': "s",
	'\u1e6a': "T",
	'\u1e6b': "t",
	'\u1e6c': "T",
	'\u1e6d': "t",
	'\u1e6e': "T",
	'\u1e6f': "t",
	'\u1e70': "T",
	'\u1e71': "t",
	'\u1e72': "U",
	'\u1e73': "u",
	'\u1e74': "U",
	'\u1e75': "u",
	'\u1e76': "U",
	'\u1e77': "u",
	'\u1e78': "U",
	'\u1e79': "u",
	'\u1e7a': "U",
	'\u1e7b': "u",
	'\u1e7c': "V",
	'\u1e7d': "v",
	'\u1e7e': "V",
	'\u1e7f': "v",
	'\u1e80': "W",
	'\u1e81': "w",
	'\u1e82': "W",
	'\u1e83': "w",
	'\u1e84': "W",
	'\u1e85': "w",
	'\u1e86': "W",
	'\u1e87': "w",
	'\u1e88': "W",
	'\u1e89': "w",
	'\u1e8a': "X",
	'\u1e8b': "x",
	'\u1e8c': "X",
	'\u1e8d': "x",
	'\u1e8e': "Y",
	'\u1e8f': "y",
	'\u1e90': "Z",
	'\u1e91': "z",
	'\u1e92': "Z",
	'\u1e93': "z",
	'\u1e94': "Z",
	'\u1e95': "z",
	'\u1e96': "h",
	'\u1e97': "t",
	'\u1e98': "w",
	'\u1e99': "y",
	'\u1ea0': "A",
	'\u1ea1': "a",
	'\u1ea2': "A",
	'\u1ea3': "a",
	'\u1ea4': "A",
	'\u1ea5': "a",
	'\u1ea6': "A",
	'\u1ea7': "a",
	'\u1ea8': "A",
	'\u1ea9': "a",
	'\u1eaa': "A",
	'\u1eab': "a",
	'\u1eac': "A",
	'\u1ead': "a",
	'\u1eae': "A",
	'\u1eaf': "a",
	'\u1eb0': "A",
	'\u1eb1': "a",
	'\u1eb2': "A",
	'\u1eb3': "a",
	'\u1eb4': "A",
	'\u1eb5': "a",
	'\u1eb6': "A",
	'\u1eb7': "a",
	'\u1eb8': "E",
	'\u1eb9': "e",
	'\u1eba': "E",
	'\u1ebb': "e",
	'\u1ebc': "E",
	'\u1ebd': "e",
	'\u1ebe': "E",
	'\u1ebf': "e",
	'\u1ec0': "E",
	'\u1ec1': "e",
	'\u1ec2': "E",
	'\u1ec3': "e",
	'\u1ec4': "E",
	'\u1ec5': "e",
	'\u1ec6': "E",
	'\u1ec7': "e",
	'\u1ec8': "I",
	'\u1ec9': "i",
	'\u1eca': "I",
	'\u1ecb': "i",
	'\u1ecc': "O",
	'\u1ecd': "o",
	'\u1ece': "O",
	'\u1ecf': "o",
	'\u1ed0': "O",
	'\u1ed1': "o",
	'\u1ed2': "O",
	'\u1ed3': "o",
	'\u1ed4': "O",
	'\u1ed5': "o",
	'\u1ed6': "O",
	'\u1ed7': "o",
	'\u1ed8': "O",
	'\u1ed9': "o",
	'\u1eda': "O",
	'\u1edb': "o",
	'\u1edc': "O",
	'\u1edd': "o",
	'\u1ede': "O",
	'\u1edf': "o",
	'\u1ee0': "O",
	'\u1ee1': "o",
	'\u1ee2': "O",
	'\u1ee3': "o",
	'\u1ee4': "U",
	'\u1ee5': "u",
	'\u1ee6': "U",
	'\u1ee7': "u",
	'\u1ee8': "U",
	'\u1ee9': "u",
	'\u1eea': "U",
	'\u1eeb': "u",
	'\u1eec': "U",
	'\u1eed': "u",
	'\u1eee': "U",
	'\u1eef': "u",
	'\u1ef0': "U",
	'\u1ef1': "u",
	'\u1ef2': "Y",
	'\u1ef3': "y",
	'\u1ef4': "Y",
	'\u1ef5': "y",
	'\u1ef6': "Y",
	'\u1ef7': "y",
	'\u1ef8': "Y",
	'\u1ef9': "y",
}

// fold is s with the marks taken off Latin letters ("metálica" -> "metalica",
// "MØ" -> "MO"), also when the mark is a separate combining character. Other
// scripts, and their marks, stay as they are.
func fold(s string) string {
	var b strings.Builder
	var prev rune
	for _, r := range s {
		switch {
		case r >= 0x300 && r < 0x370 && prev < 0x250 && unicode.IsLetter(prev):
			continue // a combining mark on a Latin letter
		case asciiFold[r] != "":
			b.WriteString(asciiFold[r])
		default:
			b.WriteRune(r)
		}
		prev = r
	}
	return b.String()
}

// firstWords is the first n words of text.
func firstWords(text string, n int) string {
	w := strings.Fields(text)
	if len(w) > n {
		w = w[:n]
	}
	return strings.Join(w, " ")
}

// Variants is the searches to run for a query, at most three. The first is
// the query itself. Then, in this order: the same without marks on Latin
// letters (when it has any), a short one (bracketed text removed, cut to six
// words) when the query has more than eight words, one without repeated words
// and edition words, and one without bracketed text and credits (also
// without edition words). A query with letters beyond ASCII goes out first as
// it was typed, only with its spaces cleaned; other scripts are never
// transliterated. The others are plain words, lower case.
func Variants(raw string) []string {
	norm := Normalize(raw)
	if norm == "" {
		return nil
	}
	first := norm
	for _, r := range raw {
		if r > 127 && unicode.IsLetter(r) {
			first = strings.Join(strings.Fields(raw), " ")
			break
		}
	}
	out := []string{first}
	seen := map[string]bool{norm: true}
	add := func(v string, minWords int) {
		n := Normalize(v)
		if n == "" || seen[n] || len(strings.Fields(n)) < minWords || len(out) >= 3 {
			return
		}
		seen[n] = true
		out = append(out, n)
	}
	add(fold(norm), 1)
	if len(strings.Fields(norm)) > 8 {
		add(firstWords(Normalize(bracketed.ReplaceAllString(raw, " ")), 6), 2)
	}
	add(wide(norm), 2)
	stripped := Normalize(withoutExtras(raw))
	if w := wide(stripped); w != "" {
		add(w, 2)
	}
	add(stripped, 2)
	return out
}

// Releases answers one search: the releases collected within FirstAnswer, or
// all of them when the search is finished sooner. Asked again for the same
// query it answers with whatever has arrived since.
func (s *Searcher) Releases(ctx context.Context, query, purpose string) ([]library.Release, error) {
	q := Normalize(query)
	if q == "" || !worthSearching(purpose) {
		return nil, nil
	}
	fresh, first := s.Fresh, s.FirstAnswer
	if fresh <= 0 {
		fresh = DefaultFresh
	}
	if first <= 0 {
		first = DefaultFirstAnswer
	}
	s.mu.Lock()
	if s.entries == nil {
		s.entries = map[string]*entry{}
	}
	s.pruneLocked(fresh)
	e := s.entries[q]
	if e != nil {
		e.mu.Lock()
		// A failed search is not remembered; a running one is never started twice.
		stale := e.finished && (e.err != nil || s.now().Sub(e.at) >= fresh)
		e.mu.Unlock()
		if stale {
			e = nil
		}
	}
	if e == nil {
		e = &entry{at: s.now(), done: make(chan struct{})}
		s.entries[q] = e
		go s.run(q, query, e, fresh)
	}
	s.mu.Unlock()
	timer := time.NewTimer(first)
	defer timer.Stop()
	select {
	case <-e.done:
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.releases, e.err
	case <-timer.C:
		if got := e.snapshot(); len(got) > 0 {
			return got, nil
		}
		// Nothing yet. An empty answer would be taken as "Soulseek has nothing"
		// and remembered by Ether, so keep the request open instead: Ether stops
		// waiting, counts this source as still pending, and its next request for
		// the same query is answered from this entry.
		select {
		case <-e.done:
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.releases, e.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case <-ctx.Done():
		if got := e.snapshot(); len(got) > 0 {
			return got, nil
		}
		return nil, ctx.Err()
	}
}

// run is the search for everyone asking the query; it outlives the request
// that started it, so a caller that gave up early does not waste it. Each
// search that finishes adds to the entry's releases.
func (s *Searcher) run(q, raw string, e *entry, fresh time.Duration) {
	defer close(e.done)
	// An idle service keeps nothing: once the entry has gone stale, drop it.
	defer func() { time.AfterFunc(fresh+time.Second, func() { s.prune(fresh) }) }()
	wait, quiet := s.Wait, s.Quiet
	if wait <= 0 {
		// A search still running by then is stopped and answered with what it has,
		// which takes about another second.
		wait = DefaultWait
	}
	if quiet <= 0 {
		// The first answer to a search often arrives 2 to 3 s in, later through a proxy: a
		// shorter quiet period ends the search before anyone has answered.
		quiet = DefaultQuiet
	}
	d, ok := s.Daemon()
	if !ok {
		s.fail(e, errNotConfigured)
		return
	}
	if err := s.notConnected(); err != nil {
		s.fail(e, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	started := time.Now()
	// The query as asked and wider ones run side by side: Soulseek matches every word against
	// a file's path, so "artist title remix" misses the folder that is just "artist - title".
	queries := Variants(raw)
	// The search as asked comes first; the others run only if the budget has room.
	slots := s.take(len(queries))
	if len(slots) == 0 {
		log.Printf("slsksource: search %q: not sent, the search budget is spent", q)
		s.fail(e, ErrTooManySearches)
		return
	}
	queries = queries[:len(slots)]
	e.mu.Lock()
	e.results = make([][]slskd.Response, len(queries))
	e.errs = make([]error, len(queries))
	e.mu.Unlock()
	var wg sync.WaitGroup
	for i, text := range queries {
		wg.Add(1)
		go func(i int, text string) {
			defer wg.Done()
			res, err := d.Search(ctx, text, quiet, 100)
			s.refundIfNotStarted(slots[i], err)
			s.add(q, e, i, res, err)
		}(i, text)
	}
	wg.Wait()
	e.mu.Lock()
	defer e.mu.Unlock()
	// One search failing does not lose the other's answer.
	failed := 0
	for _, err := range e.errs {
		if err != nil {
			failed++
		}
	}
	if failed == len(queries) {
		e.err, e.finished = e.errs[0], true
		e.results, e.errs = nil, nil
		return
	}
	e.finished = true
	n := 0
	for _, r := range e.results {
		n += len(r)
	}
	log.Printf("slsksource: search %q (%d searches side by side): %d answers, %d releases in %s", q, len(queries), n, len(e.releases), time.Since(started).Round(100*time.Millisecond))
	// Only the releases are read from now on; the raw responses can go.
	e.results, e.errs = nil, nil
}

// prune forgets the finished entries that are stale: a repeat would search
// again anyway.
func (s *Searcher) prune(fresh time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(fresh)
}

func (s *Searcher) pruneLocked(fresh time.Duration) {
	now := s.now()
	for k, old := range s.entries {
		old.mu.Lock()
		gone := old.finished && now.Sub(old.at) >= fresh
		old.mu.Unlock()
		if gone {
			delete(s.entries, k)
		}
	}
}

func (s *Searcher) fail(e *entry, err error) {
	e.mu.Lock()
	e.err, e.finished = err, true
	e.mu.Unlock()
}

// add records one finished search and rebuilds the releases from all that
// have finished so far.
func (s *Searcher) add(q string, e *entry, i int, res []slskd.Response, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.results[i], e.errs[i] = res, err
	if err != nil {
		return
	}
	e.releases = s.compose(q, e.results, e.errs)
	s.Store.Add(e.releases, s.now())
}

// compose is the answer to the searches finished so far.
func (s *Searcher) compose(q string, results [][]slskd.Response, errs []error) []library.Release {
	var responses []slskd.Response
	for i := range results {
		if errs[i] == nil {
			responses = append(responses, results[i]...)
		}
	}
	limit := 30
	if s.MaxResults != nil && s.MaxResults() > 0 {
		limit = s.MaxResults()
	}
	opts := library.Options{Query: q, LosslessOnly: s.LosslessOnly != nil && s.LosslessOnly(), Now: s.now()}
	// Folders that answered the query as asked come first and take two thirds of the answer;
	// the wider searches fill the rest, so they add to the exact matches and never crowd them out.
	all := library.Build(responses, opts)
	exact := map[string]bool{}
	if errs[0] == nil {
		for _, r := range library.Build(results[0], opts) {
			exact[r.User+"\x00"+r.Dir] = true
		}
	}
	var first, rest []library.Release
	for _, r := range all {
		if exact[r.User+"\x00"+r.Dir] {
			first = append(first, r)
		} else {
			rest = append(rest, r)
		}
	}
	keep := limit * 2 / 3
	if len(rest) == 0 {
		keep = limit
	}
	if len(first) < keep {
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
	return releases
}

type notConfigured struct{}

func (notConfigured) Error() string { return "SlskSource has no settings yet" }

var errNotConfigured error = notConfigured{}
