// Command slsksource is the SlskSource Ether stream_source plugin (remote
// runtime, URL mode over HTTPS). It answers Ether's music searches from
// Soulseek through the owner's slskd daemon, and serves the chosen file
// while slskd downloads it:
//   - GET /ether/search: releases (one user's folder each) for a query.
//   - GET /ether/files/{id}: the files of a release.
//   - GET /ether/open/{id}: starts the download and answers a /play URL.
//   - GET /play/{id}/{n}: the bytes, finished or still arriving.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	sdk "github.com/braedonsaunders/ether/sdk/go"
	"github.com/machetie/slsksource/internal/config"
	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/search"
	"github.com/machetie/slsksource/internal/serve"
	"github.com/machetie/slsksource/internal/slskd"
)

//go:embed manifest.json
var manifestJSON []byte

//go:embed settings.schema.json
var settingsSchemaJSON []byte

//go:embed i18n/en.json
var enJSON []byte

//go:embed assets/icon.svg
var iconSVG []byte

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		var v struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(manifestJSON, &v); err != nil {
			fmt.Fprintf(os.Stderr, "slsksource: manifest: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("slsksource " + v.Version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	proc := config.LoadProcess()
	config.WarnRemovedEnv()
	if err := os.MkdirAll(proc.StateDir, 0o700); err != nil {
		log.Fatalf("slsksource: state directory: %v", err)
	}
	store := config.NewStore(proc.StateDir)
	releases := library.NewStore(filepath.Join(proc.StateDir, "releases.json"))

	client := func() (*slskd.Client, bool) {
		s, ok := store.Get()
		if !ok {
			return nil, false
		}
		return slskd.New(s.SlskdURL, s.SlskdAPIKey), true
	}
	searcher := &search.Searcher{
		Daemon: func() (search.Daemon, bool) {
			c, ok := client()
			return c, ok
		},
		Store:        releases,
		LosslessOnly: func() bool { s, _ := store.Get(); return s.LosslessOnly },
		MaxResults:   func() int { s, _ := store.Get(); return s.MaxResults },
	}
	player := &serve.Server{
		Daemon: func() serve.Daemon {
			c, _ := client()
			if c == nil {
				return slskd.New("http://127.0.0.1:5030", "")
			}
			return c
		},
		Alternates: func(user string, f library.File) []serve.Source {
			var out []serve.Source
			for _, c := range releases.Copies(user, f, 3) {
				out = append(out, serve.Source{User: c.User, File: c.File})
			}
			return out
		},
		Rescue: func(ctx context.Context, f library.File) ([]serve.Source, error) {
			copies, err := searcher.FindFile(ctx, f)
			var out []serve.Source
			for _, c := range copies {
				out = append(out, serve.Source{User: c.User, File: c.File})
			}
			return out, err
		},
		DownloadsDir:  func() string { s, _ := store.Get(); return s.DownloadsDir },
		IncompleteDir: func() string { s, _ := store.Get(); return s.IncompleteDir },
		AltParallel:   2,
	}

	songs := &fallback{player: player, find: searcher.AlternatesStrict}

	var man sdk.Manifest
	if err := json.Unmarshal(manifestJSON, &man); err != nil {
		log.Fatalf("slsksource: manifest: %v", err)
	}
	var schema sdk.SettingsSchema
	if err := json.Unmarshal(settingsSchemaJSON, &schema); err != nil {
		log.Fatalf("slsksource: settings schema: %v", err)
	}
	var en map[string]string
	if err := json.Unmarshal(enJSON, &en); err != nil {
		log.Fatalf("slsksource: strings: %v", err)
	}
	man.Ether.Settings = &schema

	check := func(c context.Context) (bool, string, []string) {
		s, have := store.Get()
		if !have {
			return false, "Needs attention", []string{"Settings not received yet. Open SlskSource in Ether and save its settings."}
		}
		var details []string
		ok := true
		in, state, err := slskd.New(s.SlskdURL, s.SlskdAPIKey).LoggedIn(c)
		switch {
		case err != nil:
			ok = false
			msg := "slskd: " + err.Error()
			if h := config.Hint(s, "slskdApiKey"); strings.Contains(err.Error(), "401") && h != "" {
				msg += " (the API key is " + h + ")"
			} else if h := config.Hint(s, "slskdUrl"); h != "" && strings.Contains(err.Error(), "not answering") {
				msg += " (the address is " + h + ")"
			}
			details = append(details, msg)
		case !in:
			ok = false
			details = append(details, "slskd is not logged in to Soulseek ("+state+")")
		default:
			details = append(details, "slskd is logged in to Soulseek")
		}
		for _, d := range []struct{ name, key, dir string }{{"downloads", "downloadsDir", s.DownloadsDir}, {"incomplete", "incompleteDir", s.IncompleteDir}} {
			if _, err := os.ReadDir(d.dir); err != nil {
				ok = false
				msg := fmt.Sprintf("the %s folder %s cannot be read", d.name, d.dir)
				if h := config.Hint(s, d.key); h != "" {
					msg += " (" + h + ")"
				}
				details = append(details, msg)
			}
		}
		msg := "Ready"
		if !ok {
			msg = "Needs attention"
		}
		return ok, msg, details
	}

	useTLS := proc.TLSCert != "" && proc.TLSKey != ""
	tunnel := proc.EtherURL != ""
	if err := checkTunnelPlayBase(tunnel, proc.Listen, proc.PublicURL, useTLS); err != nil {
		log.Fatalf("slsksource: %v", err)
	}
	if _, err := playBaseFor(proc.Listen, proc.PublicURL, "x", useTLS); err != nil && proc.PublicURL != "" {
		log.Fatalf("slsksource: %v", err)
	}
	if _, err := playBaseFor(proc.Listen, "", "", useTLS); err != nil && proc.PublicURL == "" {
		log.Printf("slsksource: WARNING: %v; until then play addresses use the Host of Ether's request", err)
	}

	log.Printf("slsksource: %s", playBaseNote(proc.Listen, proc.PublicURL, useTLS, ""))
	watch := newPlayWatch()

	plugin := sdk.New(sdk.Definition{
		Manifest: man,
		Strings:  sdk.StringsCatalog{"en": en},
		Routes: sdk.Routes{
			Configure: func(c *sdk.Context, raw map[string]any) (sdk.ConfigureResponse, error) {
				s, errs := config.FromMap(raw)
				if len(errs) > 0 {
					return sdk.ConfigureResponse{Errors: errs}, nil
				}
				if err := store.Set(s, raw); err != nil {
					return sdk.ConfigureResponse{}, err
				}
				config.LogHealed(s)
				log.Printf("slsksource: settings saved (slskd %s, downloads folder %s, incomplete folder %s, API key from %s, lossless only: %t)",
					s.SlskdURL, s.DownloadsDir, s.IncompleteDir, keyOrigin(s), s.LosslessOnly)
				return sdk.ConfigureResponse{Errors: map[string]string{}}, nil
			},
			// Ether asks a source for films and episodes too; this one has none.
			Stream: func(c *sdk.Context, req sdk.StreamRequest) (sdk.StreamResponse, error) {
				return sdk.StreamResponse{Streams: []sdk.StreamItem{}}, nil
			},
			SourceSearch: func(c *sdk.Context, req sdk.SourceSearchRequest) (sdk.SourceSearchResponse, error) {
				list, err := searcher.Releases(c, req.Query, req.Purpose)
				if err != nil && c.Err() != nil {
					// Ether gave up on this request (it has sent another):
					// nobody reads the answer, and nothing went wrong.
					return sdk.SourceSearchResponse{Streams: []sdk.StreamItem{}}, nil
				}
				if err != nil {
					log.Printf("slsksource: search %q: %v", req.Query, err)
					return sdk.SourceSearchResponse{}, searchError(err)
				}
				out := sdk.SourceSearchResponse{Streams: make([]sdk.StreamItem, 0, len(list))}
				for _, r := range list {
					out.Streams = append(out.Streams, sdk.StreamItem{
						Name:  "SlskSource",
						Title: r.Name,
						Ether: &sdk.StreamEtherExt{Lazy: true, ID: r.ID, ReleaseName: r.Name, Size: r.Size},
					})
				}
				return out, nil
			},
			ReleaseFiles: func(c *sdk.Context, req sdk.ReleaseFilesRequest) (sdk.ReleaseFilesResponse, error) {
				r, ok := releases.Get(req.ID)
				if !ok {
					return sdk.ReleaseFilesResponse{}, errForgotten(req.ID)
				}
				out := sdk.ReleaseFilesResponse{Files: make([]sdk.PluginReleaseFile, 0, len(r.Files))}
				for _, f := range r.Files {
					out.Files = append(out.Files, sdk.PluginReleaseFile{Path: f.Path, Size: f.Size})
				}
				return out, nil
			},
			OpenStream: func(c *sdk.Context, req sdk.OpenStreamRequest) (sdk.OpenStreamResponse, error) {
				r, ok := releases.Get(req.StreamID)
				if !ok {
					return sdk.OpenStreamResponse{}, errForgotten(req.StreamID)
				}
				if err := badFileIndex(r, req); err != nil {
					return sdk.OpenStreamResponse{}, err
				}
				idx := fileIndex(r, req)
				if idx < 0 {
					return sdk.OpenStreamResponse{}, fmt.Errorf("release %s has no such file", req.StreamID)
				}
				// A file whose uploaders all failed lately is not asked for again:
				// say so now (410 gone: Ether takes that as a refusal and asks
				// another source in the same press).
				user, file, gone := songs.OpenRefusal(r.User, r.Files[idx])
				if gone != nil {
					return sdk.OpenStreamResponse{}, gone
				}
				// The download starts now, in its own time: Ether wants the URL
				// within 3 s and reads the bytes as they arrive.
				go func(f library.File) {
					sctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
					defer cancel()
					// A cooling file is left to the play, which looks for another copy.
					if _, cooling := player.Cooling(user, f); cooling {
						return
					}
					if err := player.Start(sctx, user, f); err != nil {
						log.Printf("slsksource: open %s: %v", req.StreamID, err)
					}
				}(file)
				playBase, err := playBaseFor(proc.Listen, proc.PublicURL, requestHostFor(tunnel, c.Headers), useTLS)
				if err != nil {
					return sdk.OpenStreamResponse{}, sdk.NewRouteError(http.StatusInternalServerError, "misconfigured", err.Error())
				}
				watch.handed(playBase)
				return sdk.OpenStreamResponse{URL: fmt.Sprintf("%s/play/%s/%d", playBase, r.ID, idx)}, nil
			},
			Health: func(c *sdk.Context) (sdk.HealthResponse, error) {
				ok, _, details := check(c)
				handed, _ := watch.state()
				problems := playProblems(watch)
				details = append(details, problems...)
				details = append(details, playBaseNote(proc.Listen, proc.PublicURL, useTLS, handed))
				if ok && len(problems) == 0 {
					return sdk.HealthResponse{Status: "ok", Reason: strings.Join(details, "; ")}, nil
				}
				return sdk.HealthResponse{Status: "attention", Reason: strings.Join(details, "; ")}, nil
			},
			Test: func(c *sdk.Context) (sdk.TestResponse, error) {
				ok, msg, details := check(c)
				return sdk.TestResponse{OK: ok, Message: msg, Details: details}, nil
			},
		},
	})

	if tunnel {
		go connectEther(ctx, plugin, proc.EtherURL, proc.StateDir, 10*time.Second)
	}

	mux := http.NewServeMux()
	static := func(contentType string, body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", contentType)
			_, _ = w.Write(body)
		}
	}
	mux.HandleFunc("GET /i18n/en.json", static("application/json", enJSON))
	mux.HandleFunc("GET /settings.schema.json", static("application/json", settingsSchemaJSON))
	mux.HandleFunc("GET /assets/icon.svg", static("image/svg+xml", iconSVG))
	servePlay := func(w http.ResponseWriter, r *http.Request) {
		watch.opened()
		rel, ok := releases.Get(r.PathValue("id"))
		n, err := strconv.Atoi(r.PathValue("n"))
		if !ok || err != nil || n < 0 || n >= len(rel.Files) {
			http.NotFound(w, r)
			return
		}
		songs.Play(w, r, rel.User, rel.Name, rel.Files[n])
	}
	mux.HandleFunc("GET /play/{id}/{n}", servePlay)
	mux.HandleFunc("HEAD /play/{id}/{n}", servePlay)
	mux.Handle("/", logRequests(sayRetryAfter(guardEther(proc.Token, plugin), searcher.RetryAfter)))

	if proc.Token == "" && !loopbackListen(proc.Listen) {
		log.Printf("slsksource: WARNING: listening on %s without SLSKSOURCE_TOKEN: only loopback callers may save settings, but anyone who can reach the port can search and start downloads", proc.Listen)
	}
	srv := &http.Server{Addr: proc.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	var err error
	if proc.TLSCert != "" && proc.TLSKey != "" {
		log.Printf("slsksource %s listening on https://%s", man.Version, proc.Listen)
		err = srv.ListenAndServeTLS(proc.TLSCert, proc.TLSKey)
	} else if tunnel {
		// Settings arrive over the tunnel; plain HTTP here only serves play links.
		log.Printf("slsksource %s listening on http://%s (play links; settings come from Ether over the tunnel)", man.Version, proc.Listen)
		err = srv.ListenAndServe()
	} else {
		log.Printf("slsksource %s listening on http://%s (no TLS: Ether cannot deliver settings; using SLSKSOURCE_* variables)", man.Version, proc.Listen)
		err = srv.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		releases.Flush()
		log.Fatalf("slsksource: %v", err)
	}
	// ListenAndServe returns as soon as Shutdown begins: wait for it to end,
	// then write what the store still holds only in memory.
	<-stopped
	releases.Flush()
}

// fileIndex is the file Ether asked for: by index, by path, or the only one.
// badFileIndex is a 400 for a file index that names no file of the release.
func badFileIndex(r library.Release, req sdk.OpenStreamRequest) error {
	if req.FileIndex != nil && (*req.FileIndex < 0 || *req.FileIndex >= len(r.Files)) {
		return sdk.NewRouteError(http.StatusBadRequest, "bad_request", fmt.Sprintf("fileIndex %d is not a file of this release (0 to %d)", *req.FileIndex, len(r.Files)-1))
	}
	if fileIndex(r, req) < 0 {
		return sdk.NewRouteError(http.StatusBadRequest, "bad_request", "name a file of this release with fileIndex or file")
	}
	return nil
}

func fileIndex(r library.Release, req sdk.OpenStreamRequest) int {
	if req.FileIndex != nil {
		if *req.FileIndex < len(r.Files) {
			return *req.FileIndex
		}
		return -1
	}
	if req.File != "" {
		for i, f := range r.Files {
			if f.Path == req.File {
				return i
			}
		}
		return -1
	}
	if len(r.Files) == 1 {
		return 0
	}
	return -1
}

// logRequests logs method, path and status (never bodies or headers).
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		log.Printf("slsksource: %s %s -> %d", r.Method, r.URL.Path, rec.status)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) { s.status = code; s.ResponseWriter.WriteHeader(code) }

// searchError answers a search the budget has no room for with 429, so that
// Ether waits for it. As a plain error (500) it counts as a failure, and after
// a few of those Ether reports that SlskSource isn't answering.
func searchError(err error) error {
	if errors.Is(err, search.ErrTooManySearches) {
		return sdk.NewRouteError(http.StatusTooManyRequests, "rate_limited", err.Error())
	}
	return err
}

// sayRetryAfter puts the time until the budget has room on a 429. Without it
// Ether waits 15 minutes.
func sayRetryAfter(next http.Handler, wait func() time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ether/search" {
			w = &retryAfterWriter{ResponseWriter: w, wait: wait}
		}
		next.ServeHTTP(w, r)
	})
}

type retryAfterWriter struct {
	http.ResponseWriter
	wait func() time.Duration
}

func (w *retryAfterWriter) WriteHeader(code int) {
	if code == http.StatusTooManyRequests {
		seconds := int(math.Ceil(w.wait().Seconds()))
		w.Header().Set("Retry-After", strconv.Itoa(max(1, seconds)))
	}
	w.ResponseWriter.WriteHeader(code)
}

// errForgotten answers a files or open call for a release the store no longer
// holds: 410 gone, which Ether counts as a refusal and asks another source.
func errForgotten(id string) error {
	return sdk.NewRouteError(http.StatusGone, "gone", fmt.Sprintf("release %s is not known (forgotten)", id))
}

// keyOrigin says where the slskd API key came from, for the log (never the key).
func keyOrigin(s config.Settings) string {
	switch s.Sources["slskdApiKey"] {
	case config.FromPage:
		return "the plugin page"
	case config.FromInstall:
		return "the install"
	}
	return "nowhere"
}
