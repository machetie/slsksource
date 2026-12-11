// Package config holds SlskSource's settings. Ether delivers them through
// POST /ether/configure (over HTTPS); the last good set is saved to
// settings.json so they survive a restart. Process options (listen address,
// TLS files, state directory) come from the environment because Ether cannot
// set them. Without TLS every setting can come from SLSKSOURCE_* variables.
package config

import (
	"encoding/json"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	// EtherURL (SLSKSOURCE_ETHER_URL, else ETHER_URL) is Ether's own address.
	// When set, the service also dials Ether (pairing code in
	// ETHER_PAIRING_CODE, saved credential in StateDir): the route for a plugin
	// installed from an .etherpkg. Empty: URL install only, as before.
	EtherURL string
}

func LoadProcess() Process {
	return Process{
		Listen:    env("SLSKSOURCE_LISTEN", "127.0.0.1:7010"),
		TLSCert:   env("SLSKSOURCE_TLS_CERT", ""),
		TLSKey:    env("SLSKSOURCE_TLS_KEY", ""),
		StateDir:  env("SLSKSOURCE_STATE_DIR", "/var/lib/slsksource"),
		PublicURL: env("SLSKSOURCE_PUBLIC_URL", ""),
		Token:     env("SLSKSOURCE_TOKEN", ""),
		EtherURL:  env("SLSKSOURCE_ETHER_URL", env("ETHER_URL", "")),
	}
}

// removedEnv lists process options that no longer exist. SlskSource ignores
// them; the defaults they used to override apply.
var removedEnv = []string{
	"SLSKSOURCE_FIRST_ANSWER", "SLSKSOURCE_SEARCH_WAIT", "SLSKSOURCE_SEARCH_QUIET",
	"SLSKSOURCE_CACHE_TTL", "SLSKSOURCE_SEARCH_BUDGET", "SLSKSOURCE_SEARCH_WINDOW",
	"SLSKSOURCE_ALT_START_AFTER", "SLSKSOURCE_ALT_PARALLEL", "SLSKSOURCE_PRESS_BUDGET",
}

// WarnRemovedEnv logs one line for each removed option that is set.
func WarnRemovedEnv() {
	for _, k := range removedEnv {
		if env(k, "") != "" {
			log.Printf("slsksource: %s is no longer an option and is ignored; the built-in value is used", k)
		}
	}
}

// Where a setting's value came from (Settings.Sources).
const (
	FromPage    = "page"    // typed on the plugin page in Ether
	FromInstall = "install" // SLSKSOURCE_* environment, set up by the installer
	FromDefault = "default" // built-in default
)

// Settings are the owner-editable settings (keys match settings.schema.json).
type Settings struct {
	SlskdURL      string
	SlskdAPIKey   string
	DownloadsDir  string
	IncompleteDir string
	LosslessOnly  bool
	MaxResults    int
	// Sources says where each of the four install-specific values came from
	// (FromPage, FromInstall or FromDefault), keyed like the schema: slskdUrl,
	// slskdApiKey, downloadsDir, incompleteDir.
	Sources map[string]string
	// Healed names saved values that were ignored because they equal an old
	// page default while the install sets something else (see FromMap).
	Healed []string
}

// field is one install-specific setting: its page key, environment variable
// and built-in default.
type field struct{ key, env, def string }

var fields = []field{
	{"slskdUrl", "SLSKSOURCE_SLSKD_URL", "http://127.0.0.1:5030"},
	{"slskdApiKey", "SLSKSOURCE_SLSKD_API_KEY", ""},
	{"downloadsDir", "SLSKSOURCE_DOWNLOADS_DIR", "/var/lib/slskd/downloads"},
	{"incompleteDir", "SLSKSOURCE_INCOMPLETE_DIR", "/var/lib/slskd/incomplete"},
}

// oldPageDefault holds what older versions of the plugin page pre-filled. A
// saved value equal to one of these may be that pre-fill rather than a choice.
var oldPageDefault = map[string]string{
	"slskdUrl":      "http://127.0.0.1:5030",
	"downloadsDir":  "/var/lib/slskd/downloads",
	"incompleteDir": "/var/lib/slskd/incomplete",
}

// InstallValue is the value this install was set up with for a page key (from
// its SLSKSOURCE_* variable), or "" when unset. Never log the API key's value.
func InstallValue(key string) string {
	for _, f := range fields {
		if f.key == key {
			return env(f.env, "")
		}
	}
	return ""
}

// FromMap converts the decoded settings map and validates it. Errors are
// keyed by JSON pointer, as Ether shows them beside the field. For the slskd
// address, API key and both folders an empty value means "what this install
// was set up with": the SLSKSOURCE_* variable, then the built-in default.
// A saved folder or address equal to an old page default counts as empty when
// the install sets something different (older pages saved those defaults and
// so overrode the Docker settings for good).
func FromMap(m map[string]any) (Settings, map[string]string) {
	s := Settings{MaxResults: 30, Sources: map[string]string{}}
	vals := map[string]string{}
	for _, f := range fields {
		v, _ := m[f.key].(string)
		v = strings.TrimSpace(v)
		inst := env(f.env, "")
		if v != "" && v == oldPageDefault[f.key] && inst != "" && strings.TrimRight(inst, "/") != strings.TrimRight(v, "/") {
			s.Healed = append(s.Healed, f.key)
			v = ""
		}
		switch {
		case v != "":
			vals[f.key], s.Sources[f.key] = v, FromPage
		case inst != "":
			vals[f.key], s.Sources[f.key] = inst, FromInstall
		default:
			vals[f.key], s.Sources[f.key] = f.def, FromDefault
		}
	}
	s.SlskdURL, s.SlskdAPIKey = vals["slskdUrl"], vals["slskdApiKey"]
	s.DownloadsDir, s.IncompleteDir = vals["downloadsDir"], vals["incompleteDir"]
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
		errs["/slskdApiKey"] = "Enter an API key from slskd's configuration (Docker: SLSKD_API_KEY in .env), or set SLSKSOURCE_SLSKD_API_KEY."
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

// LogHealed logs one line when FromMap ignored old page defaults.
func LogHealed(s Settings) {
	if len(s.Healed) == 0 {
		return
	}
	log.Printf("slsksource: saved %s equal the old plugin-page default and this install sets other values; using the install's values (clear those fields on the plugin page)", strings.Join(s.Healed, ", "))
}

// Hint explains, for one page key whose value just failed (a folder that
// cannot be read, a key slskd refused), where the value came from and what to
// do. Empty when there is nothing to add.
func Hint(s Settings, key string) string {
	switch s.Sources[key] {
	case FromPage:
		inst := InstallValue(key)
		switch {
		case inst == "":
			return "from the plugin page"
		case key == "slskdApiKey":
			return "from the plugin page; this install has its own key: clear the field on the plugin page to use it"
		}
		return "from the plugin page; this install uses " + inst + ": clear the field on the plugin page"
	case FromInstall:
		return "from this install's settings (SLSKSOURCE_*)"
	}
	return ""
}

// FromEnv is the fallback when Ether cannot deliver settings (no TLS).
func FromEnv() (Settings, bool) {
	m := map[string]any{}
	found := false
	for _, f := range fields {
		if env(f.env, "") != "" {
			found = true
		}
	}
	for k, e := range map[string]string{"losslessOnly": "SLSKSOURCE_LOSSLESS_ONLY", "maxResults": "SLSKSOURCE_MAX_RESULTS"} {
		if v := env(e, ""); v != "" {
			m[k] = v
			found = true
		}
	}
	if !found {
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
				LogHealed(s)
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
