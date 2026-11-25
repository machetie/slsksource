// Package serve fetches a release's file through slskd and serves its bytes
// to Ether. Ether asks for a URL within 3 s, long before a Soulseek download
// is finished, so the URL is ours: /play reads the file slskd is still
// writing and waits for the bytes that are not there yet.
package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// Daemon is what serve needs from slskd.
type Daemon interface {
	Download(ctx context.Context, user, filename string, size int64) error
	Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error)
}

type Server struct {
	Daemon        func() Daemon
	DownloadsDir  func() string
	IncompleteDir func() string
	// Stall is how long /play waits for new bytes before it gives up.
	Stall time.Duration
	// Poll is how often it looks for them.
	Poll time.Duration

	// Alternates lists other users' copies of the same file (same name, same
	// size), tried in turn when a download cannot start, never begins or dies.
	Alternates func(user string, f library.File) []Source
	// FirstByte is how long one source may take to deliver its first byte
	// before the next is tried. Ether gives an open 30 s in all.
	FirstByte time.Duration

	mu    sync.Mutex
	plays map[string]*play // the file as first asked for -> where it is coming from
}

// Source is one user's copy of a file.
type Source struct {
	User string
	File library.File
}

// play is the download behind one requested file: the sources that can supply
// it and the one in use.
type play struct {
	sources []Source
	idx     int
	started time.Time // when slskd was asked for sources[idx]; zero: not asked
}

func (s *Server) firstByte() time.Duration {
	if s.FirstByte > 0 {
		return s.FirstByte
	}
	return 9 * time.Second
}

func (s *Server) stall() time.Duration {
	if s.Stall > 0 {
		return s.Stall
	}
	return 90 * time.Second
}

func (s *Server) poll() time.Duration {
	if s.Poll > 0 {
		return s.Poll
	}
	return 200 * time.Millisecond
}

// sameName compares file names the way slskd's renaming leaves them
// comparable: it replaces characters a file system refuses, so only letters
// and digits are trusted.
func sameName(a, b string) bool { return squash(a) == squash(b) }

func squash(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func remoteParts(remote string) []string {
	return strings.FieldsFunc(remote, func(r rune) bool { return r == '\\' || r == '/' })
}

func findIn(dir, name string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if !e.IsDir() && sameName(e.Name(), name) {
			return filepath.Join(dir, e.Name()), true
		}
	}
	return "", false
}

// findDir is dir/name, matched as sameName matches.
func findDir(dir, name string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() && sameName(e.Name(), name) {
			return filepath.Join(dir, e.Name()), true
		}
	}
	return "", false
}

// Complete is the finished download of a file, if slskd has it: it keeps a
// finished file in <downloads>/<the remote folder's own name>/.
func (s *Server) Complete(f library.File) (string, bool) {
	parts := remoteParts(f.Remote)
	if len(parts) < 2 {
		return "", false
	}
	dir, ok := findDir(s.DownloadsDir(), parts[len(parts)-2])
	if !ok {
		return "", false
	}
	p, ok := findIn(dir, parts[len(parts)-1])
	if !ok {
		return "", false
	}
	if st, err := os.Stat(p); err != nil || st.Size() != f.Size {
		return "", false
	}
	return p, true
}

// partial is the file slskd is writing: <incomplete>/<user>/<remote folders>/.
// slskd leaves out some leading remote folders (a share's "@@..." root), so the
// remote folders are tried from each starting point.
func (s *Server) partial(user string, f library.File) (string, bool) {
	parts := remoteParts(f.Remote)
	if len(parts) < 2 {
		return "", false
	}
	userDir, ok := findDir(s.IncompleteDir(), user)
	if !ok {
		return "", false
	}
	dirs, name := parts[:len(parts)-1], parts[len(parts)-1]
	for skip := 0; skip <= len(dirs); skip++ {
		dir, ok := userDir, true
		for _, seg := range dirs[skip:] {
			if dir, ok = findDir(dir, seg); !ok {
				break
			}
		}
		if !ok {
			continue
		}
		if p, found := findIn(dir, name); found {
			return p, true
		}
	}
	return "", false
}

// state is the play for a requested file, made on first use.
func (s *Server) state(user string, f library.File) *play {
	key := user + "\x00" + f.Remote
	if s.plays == nil {
		s.plays = map[string]*play{}
	}
	p := s.plays[key]
	if p == nil {
		p = &play{sources: []Source{{User: user, File: f}}}
		if s.Alternates != nil {
			p.sources = append(p.sources, s.Alternates(user, f)...)
		}
		s.plays[key] = p
	}
	return p
}

// current is the source in use for a requested file.
func (s *Server) current(user string, f library.File) Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	return p.sources[p.idx]
}

// finished is any source's finished download of the file.
func (s *Server) finished(user string, f library.File) (string, bool) {
	s.mu.Lock()
	sources := append([]Source{}, s.state(user, f).sources...)
	s.mu.Unlock()
	for _, src := range sources {
		if p, ok := s.Complete(src.File); ok {
			return p, true
		}
	}
	return "", false
}

// Start makes sure the file is downloaded or being downloaded, from the user
// asked for or, when slskd cannot reach that user, from the next one who has
// the same file. It returns once a download is accepted; asking twice for the
// same file starts one download.
func (s *Server) Start(ctx context.Context, user string, f library.File) error {
	if _, ok := s.finished(user, f); ok {
		return nil
	}
	for {
		s.mu.Lock()
		p := s.state(user, f)
		if !p.started.IsZero() && time.Since(p.started) < 10*time.Minute {
			s.mu.Unlock()
			return nil
		}
		src := p.sources[p.idx]
		p.started = time.Now()
		s.mu.Unlock()
		err := s.Daemon().Download(ctx, src.User, src.File.Remote, src.File.Size)
		if err == nil {
			log.Printf("slsksource: download started: %s from %s (%d bytes)", path.Base(strings.ReplaceAll(src.File.Remote, "\\", "/")), src.User, src.File.Size)
			return nil
		}
		if !s.next(user, f, src, "slskd could not start it: "+err.Error()) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// next gives up on from and moves the play to the following source. It
// reports false when from was the last one; the play then starts over on a
// later request.
func (s *Server) next(user string, f library.File, from Source, why string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	if p.sources[p.idx] != from {
		return true // another reader already moved on
	}
	if p.idx+1 >= len(p.sources) {
		log.Printf("slsksource: %s from %s: %s; no other user has this file", path.Base(f.Path), from.User, why)
		p.idx, p.started = 0, time.Time{}
		return false
	}
	p.idx++
	p.started = time.Time{}
	log.Printf("slsksource: %s from %s: %s; trying %s", path.Base(f.Path), from.User, why, p.sources[p.idx].User)
	return true
}

var mimeByExt = map[string]string{
	".flac": "audio/flac", ".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".alac": "audio/mp4", ".ogg": "audio/ogg",
	".opus": "audio/opus", ".wav": "audio/wav", ".aiff": "audio/aiff", ".aif": "audio/aiff", ".ape": "audio/x-ape", ".wv": "audio/x-wavpack",
}

// parseRange reads a single "bytes=a-b" range against size. ok is false for
// anything else (no header, several ranges, an unsatisfiable one).
func parseRange(h string, size int64) (start, end int64, ok bool) {
	h = strings.TrimSpace(h)
	if !strings.HasPrefix(h, "bytes=") || strings.Contains(h, ",") {
		return 0, 0, false
	}
	a, b, found := strings.Cut(strings.TrimPrefix(h, "bytes="), "-")
	if !found {
		return 0, 0, false
	}
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "" && b != "": // the last b bytes
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, true
	case a != "":
		st, err := strconv.ParseInt(a, 10, 64)
		if err != nil || st < 0 || st >= size {
			return 0, 0, false
		}
		en := size - 1
		if b != "" {
			v, err := strconv.ParseInt(b, 10, 64)
			if err != nil || v < st {
				return 0, 0, false
			}
			if v < en {
				en = v
			}
		}
		return st, en, true
	}
	return 0, 0, false
}

// Play serves one file of a release, finished or still arriving.
func (s *Server) Play(w http.ResponseWriter, r *http.Request, user string, f library.File) {
	ext := strings.ToLower(path.Ext(f.Path))
	if m := mimeByExt[ext]; m != "" {
		w.Header().Set("Content-Type", m)
	}
	if p, ok := s.finished(user, f); ok {
		http.ServeFile(w, r, p)
		return
	}
	if err := s.Start(r.Context(), user, f); err != nil {
		http.Error(w, "the download could not be started", http.StatusBadGateway)
		log.Printf("slsksource: play: start: %v", err)
		return
	}
	start, end := int64(0), f.Size-1
	status := http.StatusOK
	if h := r.Header.Get("Range"); h != "" {
		st, en, ok := parseRange(h, f.Size)
		if !ok {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", f.Size))
			http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		start, end, status = st, en, http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, f.Size))
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(status)
		return
	}
	wrote := false
	err := s.copyGrowing(r.Context(), user, f, start, end, func(b []byte) error {
		if !wrote {
			w.WriteHeader(status)
			wrote = true
		}
		_, werr := w.Write(b)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		return werr
	})
	if err != nil && !wrote {
		w.Header().Del("Content-Length")
		w.Header().Del("Content-Range")
		http.Error(w, "the file did not arrive", http.StatusBadGateway)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("slsksource: play %s: %v", path.Base(f.Path), err)
	}
}

// copyGrowing sends bytes start..end of the file to out, reading a finished
// copy when there is one and the arriving one otherwise, and waiting for bytes
// that have not arrived. A source that delivers nothing in FirstByte, or whose
// transfer slskd ends without success, is dropped for the next user with the
// same file (same size, so the bytes line up). It fails when no source is
// left or nothing new arrives for Stall.
func (s *Server) copyGrowing(ctx context.Context, user string, f library.File, start, end int64, out func([]byte) error) error {
	pos := start
	buf := make([]byte, 128<<10)
	lastProgress := time.Now()
	lastCheck := time.Time{}
	for pos <= end {
		if err := ctx.Err(); err != nil {
			return err
		}
		src := s.current(user, f)
		p, complete := s.finished(user, f)
		if !complete {
			p, _ = s.partial(src.User, src.File)
		}
		n := 0
		if p != "" {
			if fh, err := os.Open(p); err == nil {
				want := int64(len(buf))
				if rest := end - pos + 1; rest < want {
					want = rest
				}
				n, _ = fh.ReadAt(buf[:want], pos)
				fh.Close()
			}
		}
		if n > 0 {
			if err := out(buf[:n]); err != nil {
				return err
			}
			pos += int64(n)
			lastProgress = time.Now()
			continue
		}
		if complete {
			return io.ErrUnexpectedEOF
		}
		if time.Since(lastProgress) > s.stall() {
			s.next(user, f, src, "stalled")
			return fmt.Errorf("no new bytes for %s", s.stall())
		}
		// Is this source any use? slskd may have ended the transfer, or the
		// user may have us in a queue with nothing on disk yet.
		why := ""
		if time.Since(lastCheck) > 2*time.Second {
			lastCheck = time.Now()
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			tr, ok, err := s.Daemon().Transfer(cctx, src.User, src.File.Remote)
			cancel()
			if err == nil && ok && tr.Done() && !tr.Succeeded() {
				why = "slskd ended the transfer: " + tr.State
			}
		}
		if why == "" && p == "" && time.Since(s.startedAt(user, f)) > s.firstByte() {
			why = fmt.Sprintf("nothing arrived in %s", s.firstByte())
		}
		if why != "" {
			if !s.next(user, f, src, why) {
				return errors.New(why)
			}
			if err := s.Start(ctx, user, f); err != nil {
				return err
			}
			lastProgress = time.Now()
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.poll()):
		}
	}
	return nil
}

// startedAt is when slskd was asked for the source in use.
func (s *Server) startedAt(user string, f library.File) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	if p.started.IsZero() {
		return time.Now()
	}
	return p.started
}
