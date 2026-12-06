package serve

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// modelDaemon is a slskd whose users never deliver, each in its own way. It
// checks, on every download it is asked for, the two rules that keep a
// Soulseek account from being banned: no user is asked while the file cools,
// and no user is asked twice in one pass.
type modelDaemon struct {
	s   *Server
	rnd *rand.Rand

	mu         sync.Mutex
	mode       map[string]string // user -> refuse | notenq | rejected | silent | frozen
	record     map[string]string // user -> the state of slskd's record, once one exists
	epoch      map[string]string // user -> the pass it was last asked in
	downloads  int
	violations []string
}

func (d *modelDaemon) Download(ctx context.Context, user, filename string, size int64) error {
	d.mu.Lock()
	delay := time.Duration(d.rnd.Intn(4)) * time.Millisecond
	mode := d.mode[user]
	d.mu.Unlock()

	// The server holds no lock while it asks slskd, so its state can be read.
	d.s.mu.Lock()
	var pass string
	for _, p := range d.s.plays {
		pass = fmt.Sprintf("%d/%d", p.failures, p.coolUntil.UnixNano())
		if d.s.clock().Before(p.coolUntil) {
			d.fail("%s asked while the file cools (failures %d)", user, p.failures)
		}
	}
	d.s.mu.Unlock()

	d.mu.Lock()
	d.downloads++
	if d.epoch[user] == pass {
		d.violations = append(d.violations, fmt.Sprintf("%s asked twice in pass %s", user, pass))
	}
	d.epoch[user] = pass
	d.mu.Unlock()

	time.Sleep(delay) // slskd takes a moment; the old record is still the newest
	d.mu.Lock()
	defer d.mu.Unlock()
	switch mode {
	case "refuse":
		return errors.New("slskd answered 500: User " + user + " appears to be offline")
	case "notenq":
		return fmt.Errorf("%w from %s", slskd.ErrNotEnqueued, user)
	case "rejected":
		d.record[user] = "Completed, Rejected"
	case "silent":
		d.record[user] = "Queued, Remotely"
	case "frozen":
		d.record[user] = "InProgress"
	}
	return nil
}

func (d *modelDaemon) fail(format string, a ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.violations = append(d.violations, fmt.Sprintf(format, a...))
}

func (d *modelDaemon) Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, ok := d.record[user]
	if !ok {
		return slskd.Transfer{}, false, nil
	}
	tr := slskd.Transfer{Filename: filename, State: st}
	if st == "InProgress" {
		tr.BytesTransferred = 5000 // stuck: the count never moves
	}
	return tr, true, nil
}

// TestNoUserIsAskedTwiceInAPassNorWhileTheFileCools drives a file whose
// sources all fail through many rounds of concurrent requests, some cancelled
// part-way, with the clock jumping between rounds.
func TestNoUserIsAskedTwiceInAPassNorWhileTheFileCools(t *testing.T) {
	t.Parallel()
	seeds := 40
	if testing.Short() {
		seeds = 10
	}
	modes := []string{"refuse", "notenq", "rejected", "silent", "frozen"}
	for seed := 0; seed < seeds; seed++ {
		rnd := rand.New(rand.NewSource(int64(seed)))
		root := t.TempDir()
		down, inc := filepath.Join(root, "downloads"), filepath.Join(root, "incomplete")
		_ = os.MkdirAll(down, 0o755)
		_ = os.MkdirAll(inc, 0o755)
		clk := newClock()
		d := &modelDaemon{rnd: rand.New(rand.NewSource(int64(seed) + 1000)), mode: map[string]string{}, record: map[string]string{}, epoch: map[string]string{}}
		s := &Server{
			Daemon: func() Daemon { return d }, DownloadsDir: func() string { return down }, IncompleteDir: func() string { return inc },
			Poll: 2 * time.Millisecond, Stall: 80 * time.Millisecond, OpenLimit: 120 * time.Millisecond, RescueWait: 15 * time.Millisecond,
			BusyWait: time.Millisecond, ReviveEvery: time.Nanosecond, now: clk.Now,
		}
		d.s = s
		users := []string{"peer", "second", "third"}[:1+rnd.Intn(3)]
		for _, u := range users {
			d.mode[u] = modes[rnd.Intn(len(modes))]
		}
		if len(users) > 1 {
			s.Alternates = func(string, library.File) []Source {
				var out []Source
				for _, u := range users[1:] {
					out = append(out, Source{User: u, File: track})
				}
				return out
			}
		}
		rescue := rnd.Intn(4) // 0: none; 1: finds nobody; 2: finds one more user; 3: runs until cancelled
		if rescue > 0 {
			d.mu.Lock()
			d.mode["found"] = modes[rnd.Intn(len(modes))]
			d.mu.Unlock()
			s.Rescue = func(ctx context.Context, f library.File) ([]Source, error) {
				switch rescue {
				case 2:
					return []Source{{User: "found", File: f}}, nil
				case 3:
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, nil
			}
		}
		// A stale partial from some earlier day, sometimes.
		if rnd.Intn(3) == 0 {
			dir := filepath.Join(inc, "peer", "music", "Metallica")
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content()[:rnd.Intn(2000)], 0o644)
		}

		play := func(ctx context.Context) {
			req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
			s.Play(httptest.NewRecorder(), req, "peer", track)
		}
		for round := 0; round < 14; round++ {
			// The clock runs while requests are served: 1 s every 2 ms.
			tick := make(chan struct{})
			var ticking sync.WaitGroup
			ticking.Add(1)
			go func() {
				defer ticking.Done()
				for {
					select {
					case <-tick:
						return
					case <-time.After(2 * time.Millisecond):
						clk.Advance(time.Second)
					}
				}
			}()
			var wg sync.WaitGroup
			for i, n := 0, rnd.Intn(5); i < n; i++ {
				op, cut := rnd.Intn(3), time.Duration(rnd.Intn(40))*time.Millisecond
				wg.Add(1)
				go func() {
					defer wg.Done()
					ctx := context.Background()
					if cut > 0 { // a listener who leaves part-way
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, cut)
						defer cancel()
					}
					switch op {
					case 0:
						_ = s.Start(ctx, "peer", track)
					case 1:
						play(ctx)
					default:
						s.Cooling("peer", track)
					}
				}()
			}
			wg.Wait()
			// One listener who stays to the end, so an attempt left under way
			// is always judged.
			play(context.Background())
			close(tick)
			ticking.Wait()
			clk.Advance([]time.Duration{0, 30 * time.Second, 61 * time.Second, 3 * time.Minute, 11 * time.Minute}[rnd.Intn(5)])
		}
		d.mu.Lock()
		violations, downloads := d.violations, d.downloads
		d.mu.Unlock()
		if len(violations) > 0 {
			t.Fatalf("seed %d (users %v, modes %v, rescue %d): %v", seed, users, d.mode, rescue, violations)
		}
		if downloads == 0 {
			t.Fatalf("seed %d: nobody was ever asked", seed)
		}
		if n := failures(s); n > downloads {
			t.Fatalf("seed %d: %d failed passes for %d downloads: a pass cooled without asking anyone", seed, n, downloads)
		}
	}
}
