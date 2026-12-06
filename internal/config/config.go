// Package config holds SlskSource's settings. Ether delivers them through
// POST /ether/configure (over HTTPS); the last good set is saved to
// settings.json so they survive a restart. Process options (listen address,
// TLS files, state directory) come from the environment because Ether cannot
// set them. Without TLS every setting can come from SLSKSOURCE_* variables.
package config

import (
	"encoding/json"
	"log"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Process struct {
	Listen   string
	TLSCert  string
	TLSKey   string
	StateDir string
	// PublicURL (SLSKSOURCE_PUBLIC_URL) is the address Ether reaches this
	// service at, when the listen address names no usable host.
	PublicURL string
	// Token (SLSKSOURCE_TOKEN) is a shared secret every /ether/ call must carry
	// (header X-Ether-Plugin-Credential or query parameter token). Empty: only
	// loopback callers may change settings.
	Token string

	// Search timing and budget (SLSKSOURCE_FIRST_ANSWER, _SEARCH_WAIT, _SEARCH_QUIET,
	// _CACHE_TTL, _SEARCH_WINDOW take a duration such as "2.5s" or plain seconds;
	// _SEARCH_BUDGET a count). 0 means the default of the search package.
	FirstAnswer  time.Duration
	SearchWait   time.Duration
	SearchQuiet  time.Duration
	CacheTTL     time.Duration
	SearchBudget int
	BudgetWindow time.Duration

	// Alternate peers (SLSKSOURCE_ALT_START_AFTER a duration, _ALT_PARALLEL a
	// count): 0 means the default (3 s, 2 at once); ALT_PARALLEL=1 asks one
	// peer at a time.
	AltStartAfter time.Duration
	AltParallel   int

	// PressBudget (SLSKSOURCE_PRESS_BUDGET, 5s to 28s) is the total time one
	// press may wait for its first byte across all the copies it tries; 0 means
	// the default (20 s, leaving Ether 10 s of its 30 s to open a stream).
	PressBudget time.Duration
}

func LoadProcess() Process {
	return Process{
		Listen:    env("SLSKSOURCE_LISTEN", "127.0.0.1:7010"),
		TLSCert:   env("SLSKSOURCE_TLS_CERT", ""),
		TLSKey:    env("SLSKSOURCE_TLS_KEY", ""),
		StateDir:  env("SLSKSOURCE_STATE_DIR", "/var/lib/slsksource"),
		PublicURL: env("SLSKSOURCE_PUBLIC_URL", ""),
		Token:     env("SLSKSOURCE_TOKEN", ""),

		FirstAnswer:  envDuration("SLSKSOURCE_FIRST_ANSWER", 200*time.Millisecond, 10*time.Second),
		SearchWait:   envDuration("SLSKSOURCE_SEARCH_WAIT", time.Second, time.Minute),
		SearchQuiet:  envDuration("SLSKSOURCE_SEARCH_QUIET", 500*time.Millisecond, 30*time.Second),
		CacheTTL:     envDuration("SLSKSOURCE_CACHE_TTL", 5*time.Second, time.Hour),
		SearchBudget: envInt("SLSKSOURCE_SEARCH_BUDGET", 1, 200),
		BudgetWindow: envDuration("SLSKSOURCE_SEARCH_WINDOW", 10*time.Second, time.Hour),

		AltStartAfter: envDuration("SLSKSOURCE_ALT_START_AFTER", 500*time.Millisecond, 30*time.Second),
		AltParallel:   envInt("SLSKSOURCE_ALT_PARALLEL", 1, 5),

		PressBudget: envDuration("SLSKSOURCE_PRESS_BUDGET", 5*time.Second, 28*time.Second),
	}
}

// envDuration reads a duration ("2.5s", "2m") or a number of seconds between
// min and max. It is 0, which selects the default, when the variable is unset;
// a value that is not understood, not finite or out of range also gives 0, with
// one log line naming the variable and the bad value.
func envDuration(k string, min, max time.Duration) time.Duration {
	v := env(k, "")
	if v == "" {
		return 0
	}
	d, ok := time.Duration(0), false
	if pd, err := time.ParseDuration(v); err == nil {
		d, ok = pd, true
	} else if f, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) &&
		f >= min.Seconds() && f <= max.Seconds() { // checked in seconds: no overflow
		d, ok = time.Duration(f*float64(time.Second)), true
	}
	if !ok || d < min || d > max {
		log.Printf("slsksource: %s=%q is not a duration from %s to %s (such as \"2.5s\" or plain seconds); using the default", k, v, min, max)
		return 0
	}
	return d
}

// envInt reads a whole number between min and max; 0 (the default) when
// unset, or not understood or out of range, which is logged.
func envInt(k string, min, max int) int {
	v := env(k, "")
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > max {
		log.Printf("slsksource: %s=%q is not a whole number from %d to %d; using the default", k, v, min, max)
		return 0
	}
	return n
}

// Settings are the owner-editable settings (keys match settings.schema.json).
type Settings struct {
	SlskdURL      string
	SlskdAPIKey   string
	DownloadsDir  string
	IncompleteDir string
	LosslessOnly  bool
	MaxResults    int
}

func defaults() Settings {
	return Settings{SlskdURL: "http://127.0.0.1:5030", DownloadsDir: "/var/lib/slskd/downloads", IncompleteDir: "/var/lib/slskd/incomplete", MaxResults: 30}
}

// FromMap converts the decoded settings map and validates it. Errors are
// keyed by JSON pointer, as Ether shows them beside the field.
func FromMap(m map[string]any) (Settings, map[string]string) {
	s := defaults()
	str := func(k string, dst *string) {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			*dst = strings.TrimSpace(v)
		}
	}
	str("slskdUrl", &s.SlskdURL)
	str("slskdApiKey", &s.SlskdAPIKey)
	str("downloadsDir", &s.DownloadsDir)
	str("incompleteDir", &s.IncompleteDir)
	switch v := m["losslessOnly"].(type) {
	case bool:
		s.LosslessOnly = v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes", "on":
			s.LosslessOnly = true
		}
	}
	switch v := m["maxResults"].(type) {
	case float64:
		s.MaxResults = int(v)
	case int:
		s.MaxResults = v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			s.MaxResults = n
		} else {
			log.Printf("slsksource: maxResults %q is not a number; using %d", v, s.MaxResults)
		}
	}
	s.SlskdURL = strings.TrimRight(s.SlskdURL, "/")
	errs := map[string]string{}
	if s.SlskdAPIKey == "" {
		errs["/slskdApiKey"] = "Enter an API key from slskd's configuration."
	}
	if u, err := url.Parse(s.SlskdURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs["/slskdUrl"] = "Enter the address with http:// or https://, such as http://127.0.0.1:5030 (SLSKSOURCE_SLSKD_URL when set by environment)."
	}
	if !filepath.IsAbs(s.DownloadsDir) {
		errs["/downloadsDir"] = "Enter the full path of the folder."
	}
	if !filepath.IsAbs(s.IncompleteDir) {
		errs["/incompleteDir"] = "Enter the full path of the folder."
	}
	if s.MaxResults < 5 || s.MaxResults > 100 {
		log.Printf("slsksource: maxResults %d is outside 5 to 100; using 30", s.MaxResults)
		s.MaxResults = 30
	}
	return s, errs
}

// FromEnv is the fallback when Ether cannot deliver settings (no TLS).
func FromEnv() (Settings, bool) {
	m := map[string]any{}
	for k, e := range map[string]string{
		"slskdUrl": "SLSKSOURCE_SLSKD_URL", "slskdApiKey": "SLSKSOURCE_SLSKD_API_KEY",
		"downloadsDir": "SLSKSOURCE_DOWNLOADS_DIR", "incompleteDir": "SLSKSOURCE_INCOMPLETE_DIR",
		"losslessOnly": "SLSKSOURCE_LOSSLESS_ONLY", "maxResults": "SLSKSOURCE_MAX_RESULTS",
	} {
		if v := env(e, ""); v != "" {
			m[k] = v
		}
	}
	if len(m) == 0 {
		return Settings{}, false
	}
	s, errs := FromMap(m)
	return s, len(errs) == 0
}

// Store keeps the current settings in memory and on disk (mode 0600).
type Store struct {
	mu   sync.RWMutex
	cur  Settings
	have bool
	path string
}

func NewStore(stateDir string) *Store {
	st := &Store{path: filepath.Join(stateDir, "settings.json")}
	if b, err := os.ReadFile(st.path); err == nil {
		var m map[string]any
		if json.Unmarshal(b, &m) == nil {
			if s, errs := FromMap(m); len(errs) == 0 {
				st.cur, st.have = s, true
			}
		}
	}
	if !st.have {
		if s, ok := FromEnv(); ok {
			st.cur, st.have = s, true
		}
	}
	return st
}

func (st *Store) Get() (Settings, bool) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.cur, st.have
}

// Set saves validated settings (the raw map from Ether, secrets included).
func (st *Store) Set(s Settings, raw map[string]any) error {
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, st.path); err != nil {
		return err
	}
	st.mu.Lock()
	st.cur, st.have = s, true
	st.mu.Unlock()
	return nil
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
