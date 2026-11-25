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

	mu      sync.Mutex
	started map[string]time.Time // user + "\x00" + remote -> when we asked slskd for it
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

// Start makes sure the file is downloaded or being downloaded. It returns
// at once; asking twice for the same file starts one download.
func (s *Server) Start(ctx context.Context, user string, f library.File) error {
	if _, ok := s.Complete(f); ok {
		return nil
	}
	key := user + "\x00" + f.Remote
	s.mu.Lock()
	if s.started == nil {
		s.started = map[string]time.Time{}
	}
	at, running := s.started[key]
	if running && time.Since(at) < 10*time.Minute {
		s.mu.Unlock()
		return nil
	}
	s.started[key] = time.Now()
	s.mu.Unlock()
	if err := s.Daemon().Download(ctx, user, f.Remote, f.Size); err != nil {
		s.mu.Lock()
		delete(s.started, key)
		s.mu.Unlock()
		return err
	}
	log.Printf("slsksource: download started: %s from %s (%d bytes)", path.Base(strings.ReplaceAll(f.Remote, "\\", "/")), user, f.Size)
	return nil
}

func (s *Server) forget(user string, f library.File) {
	s.mu.Lock()
	delete(s.started, user+"\x00"+f.Remote)
	s.mu.Unlock()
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
	if p, ok := s.Complete(f); ok {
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

// copyGrowing sends bytes start..end of the file to out, reading the finished
// file when there is one and the arriving one otherwise, and waiting for bytes
// that have not arrived. It fails when nothing new arrives for Stall, or slskd
// says the transfer ended without success.
func (s *Server) copyGrowing(ctx context.Context, user string, f library.File, start, end int64, out func([]byte) error) error {
	pos := start
	buf := make([]byte, 128<<10)
	lastProgress := time.Now()
	lastCheck := time.Time{}
	for pos <= end {
		if err := ctx.Err(); err != nil {
			return err
		}
		p, complete := s.Complete(f)
		if !complete {
			p, _ = s.partial(user, f)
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
			s.forget(user, f)
			return fmt.Errorf("no new bytes for %s", s.stall())
		}
		// Now and then ask slskd whether the transfer died, so a refused or
		// cancelled download fails here and not after the whole stall.
		if time.Since(lastCheck) > 3*time.Second {
			lastCheck = time.Now()
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			tr, ok, err := s.Daemon().Transfer(cctx, user, f.Remote)
			cancel()
			if err == nil && ok && tr.Done() && !tr.Succeeded() {
				s.forget(user, f)
				return fmt.Errorf("slskd ended the transfer: %s", tr.State)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.poll()):
		}
	}
	return nil
}
