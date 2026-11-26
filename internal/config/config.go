// Package config holds SlskSource's settings. Ether delivers them through
// POST /ether/configure (over HTTPS); the last good set is saved to
// settings.json so they survive a restart. Process options (listen address,
// TLS files, state directory) come from the environment because Ether cannot
// set them. Without TLS every setting can come from SLSKSOURCE_* variables.
package config

import (
	"encoding/json"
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

	// Search timing and budget (SLSKSOURCE_FIRST_ANSWER, _SEARCH_WAIT, _SEARCH_QUIET,
	// _CACHE_TTL, _SEARCH_WINDOW take a duration such as "2.5s" or plain seconds;
	// _SEARCH_BUDGET a count). 0 means the default of the search package.
	FirstAnswer  time.Duration
	SearchWait   time.Duration
	SearchQuiet  time.Duration
	CacheTTL     time.Duration
	SearchBudget int
	BudgetWindow time.Duration
}

func LoadProcess() Process {
	return Process{
		Listen:   env("SLSKSOURCE_LISTEN", "127.0.0.1:7010"),
		TLSCert:  env("SLSKSOURCE_TLS_CERT", ""),
		TLSKey:   env("SLSKSOURCE_TLS_KEY", ""),
		StateDir: env("SLSKSOURCE_STATE_DIR", "/var/lib/slsksource"),

		FirstAnswer:  envDuration("SLSKSOURCE_FIRST_ANSWER"),
		SearchWait:   envDuration("SLSKSOURCE_SEARCH_WAIT"),
		SearchQuiet:  envDuration("SLSKSOURCE_SEARCH_QUIET"),
		CacheTTL:     envDuration("SLSKSOURCE_CACHE_TTL"),
		SearchBudget: envInt("SLSKSOURCE_SEARCH_BUDGET"),
		BudgetWindow: envDuration("SLSKSOURCE_SEARCH_WINDOW"),
	}
}

// envDuration reads a duration ("2.5s", "2m") or a number of seconds; 0 when
// unset or not understood, which selects the default.
func envDuration(k string) time.Duration {
	v := env(k, "")
	if v == "" {
		return 0
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
		return time.Duration(f * float64(time.Second))
	}
	return 0
}

func envInt(k string) int {
	if n, err := strconv.Atoi(env(k, "")); err == nil && n > 0 {
		return n
	}
	return 0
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
		s.LosslessOnly = v == "true" || v == "1"
	}
	switch v := m["maxResults"].(type) {
	case float64:
		s.MaxResults = int(v)
	case int:
		s.MaxResults = v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			s.MaxResults = n
		}
	}
	s.SlskdURL = strings.TrimRight(s.SlskdURL, "/")
	errs := map[string]string{}
	if s.SlskdAPIKey == "" {
		errs["/slskdApiKey"] = "Enter an API key from slskd's configuration."
	}
	if !filepath.IsAbs(s.DownloadsDir) {
		errs["/downloadsDir"] = "Enter the full path of the folder."
	}
	if !filepath.IsAbs(s.IncompleteDir) {
		errs["/incompleteDir"] = "Enter the full path of the folder."
	}
	if s.MaxResults < 5 || s.MaxResults > 100 {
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
