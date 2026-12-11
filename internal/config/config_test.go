package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// logged returns what is logged until the test ends.
func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(orig) })
	return &b
}

func TestRemovedOptionsAreWarnedAboutAndIgnored(t *testing.T) {
	out := logged(t)
	WarnRemovedEnv()
	if out.Len() != 0 {
		t.Errorf("nothing set, nothing logged: %q", out)
	}
	for _, k := range removedEnv {
		out := logged(t)
		t.Setenv(k, "7")
		WarnRemovedEnv()
		if l := out.String(); !strings.Contains(l, k) || strings.Count(l, "\n") != 1 {
			t.Errorf("%s: one line naming it expected, got %q", k, l)
		}
		t.Setenv(k, "")
	}
	if len(removedEnv) != 9 {
		t.Errorf("9 options were removed, list has %d", len(removedEnv))
	}
}

func TestLosslessOnlyReadsAnyCaseAndSpelling(t *testing.T) {
	for in, want := range map[string]bool{"True": true, "TRUE": true, "true": true, "1": true, "yes": true, "Yes": true, "on": true, " ON ": true, "false": false, "0": false, "no": false, "maybe": false} {
		s, _ := FromMap(map[string]any{"losslessOnly": in})
		if s.LosslessOnly != want {
			t.Errorf("%q: %v", in, s.LosslessOnly)
		}
	}
}

func TestMaxResultsOutOfRangeIsResetAndLogged(t *testing.T) {
	for _, in := range []any{500, 3, float64(0), "abc", "101"} {
		out := logged(t)
		s, _ := FromMap(map[string]any{"maxResults": in})
		if s.MaxResults != 30 || !strings.Contains(out.String(), "maxResults") {
			t.Errorf("%v: %d, log %q", in, s.MaxResults, out)
		}
	}
	out := logged(t)
	if s, _ := FromMap(map[string]any{"maxResults": 50}); s.MaxResults != 50 || out.Len() != 0 {
		t.Errorf("a good value is kept silently: %d %q", s.MaxResults, out)
	}
}

func TestASlskdUrlWithoutSchemeIsRefusedNamingTheEnvVar(t *testing.T) {
	_, errs := FromMap(map[string]any{"slskdUrl": "localhost:5030", "slskdApiKey": "k"})
	if !strings.Contains(errs["/slskdUrl"], "SLSKSOURCE_SLSKD_URL") {
		t.Errorf("%v", errs)
	}
}

func dockerEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SLSKSOURCE_SLSKD_URL", "http://slskd:5030")
	t.Setenv("SLSKSOURCE_SLSKD_API_KEY", "envkey")
	t.Setenv("SLSKSOURCE_DOWNLOADS_DIR", "/downloads")
	t.Setenv("SLSKSOURCE_INCOMPLETE_DIR", "/incomplete")
}

func TestEmptyPageValuesUseTheInstallThenTheBuiltInDefault(t *testing.T) {
	dockerEnv(t)
	s, errs := FromMap(map[string]any{"slskdUrl": "", "downloadsDir": " ", "incompleteDir": ""})
	if len(errs) != 0 || s.SlskdURL != "http://slskd:5030" || s.SlskdAPIKey != "envkey" || s.DownloadsDir != "/downloads" || s.IncompleteDir != "/incomplete" {
		t.Fatalf("%+v %v", s, errs)
	}
	for _, k := range []string{"slskdUrl", "slskdApiKey", "downloadsDir", "incompleteDir"} {
		if s.Sources[k] != FromInstall {
			t.Errorf("%s: source %q", k, s.Sources[k])
		}
	}
	for _, e := range []string{"SLSKSOURCE_SLSKD_URL", "SLSKSOURCE_DOWNLOADS_DIR", "SLSKSOURCE_INCOMPLETE_DIR"} {
		t.Setenv(e, "")
	}
	s, _ = FromMap(map[string]any{})
	if s.SlskdURL != "http://127.0.0.1:5030" || s.DownloadsDir != "/var/lib/slskd/downloads" || s.Sources["downloadsDir"] != FromDefault {
		t.Errorf("built-in defaults expected: %+v", s)
	}
}

func TestKeyNeededOnlyWhenNeitherPageNorInstallHasOne(t *testing.T) {
	if _, errs := FromMap(map[string]any{}); errs["/slskdApiKey"] == "" {
		t.Errorf("no key anywhere must be an error: %v", errs)
	}
	t.Setenv("SLSKSOURCE_SLSKD_API_KEY", "envkey")
	if _, errs := FromMap(map[string]any{}); len(errs) != 0 {
		t.Errorf("%v", errs)
	}
	s, _ := FromMap(map[string]any{"slskdApiKey": "pagekey"})
	if s.SlskdAPIKey != "pagekey" || s.Sources["slskdApiKey"] != FromPage {
		t.Errorf("a typed key wins: %+v", s)
	}
}

func TestOldPageDefaultsHealWhenInstallDiffers(t *testing.T) {
	dockerEnv(t)
	out := logged(t)
	saved := map[string]any{"slskdUrl": "http://127.0.0.1:5030", "slskdApiKey": "k", "downloadsDir": "/var/lib/slskd/downloads", "incompleteDir": "/var/lib/slskd/incomplete"}
	s, errs := FromMap(saved)
	if len(errs) != 0 || s.SlskdURL != "http://slskd:5030" || s.DownloadsDir != "/downloads" || s.IncompleteDir != "/incomplete" || len(s.Healed) != 3 {
		t.Fatalf("%+v %v", s, errs)
	}
	if s.SlskdAPIKey != "k" || s.Sources["slskdApiKey"] != FromPage {
		t.Errorf("the key is not healed: %+v", s)
	}
	LogHealed(s)
	if strings.Count(out.String(), "\n") != 1 || strings.Contains(out.String(), "envkey") {
		t.Errorf("one line, no key: %q", out)
	}
	// A real choice (not the old default) is kept.
	s, _ = FromMap(map[string]any{"downloadsDir": "/music"})
	if s.DownloadsDir != "/music" || len(s.Healed) != 0 {
		t.Errorf("%+v", s)
	}
}

func TestOldPageDefaultsStayOnSystemdInstalls(t *testing.T) {
	saved := map[string]any{"slskdApiKey": "k", "slskdUrl": "http://127.0.0.1:5030", "downloadsDir": "/var/lib/slskd/downloads"}
	for _, same := range []string{"", "/var/lib/slskd/downloads/"} {
		t.Setenv("SLSKSOURCE_DOWNLOADS_DIR", same)
		s, _ := FromMap(saved)
		if len(s.Healed) != 0 || s.DownloadsDir != "/var/lib/slskd/downloads" {
			t.Errorf("env %q: %+v", same, s)
		}
	}
}

func TestStoreHealsAnExistingSettingsFile(t *testing.T) {
	dockerEnv(t)
	dir := t.TempDir()
	old := `{"slskdUrl":"http://127.0.0.1:5030","slskdApiKey":"k","downloadsDir":"/var/lib/slskd/downloads","incompleteDir":"/var/lib/slskd/incomplete","losslessOnly":true}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	out := logged(t)
	s, ok := NewStore(dir).Get()
	if !ok || s.DownloadsDir != "/downloads" || s.SlskdURL != "http://slskd:5030" || !s.LosslessOnly {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(out.String(), "old plugin-page default") {
		t.Errorf("one line saying so expected: %q", out)
	}
}

func TestHintSaysWhereTheValueCameFrom(t *testing.T) {
	dockerEnv(t)
	s, _ := FromMap(map[string]any{"downloadsDir": "/srv/x", "slskdApiKey": "bad"})
	if h := Hint(s, "downloadsDir"); !strings.Contains(h, "plugin page") || !strings.Contains(h, "/downloads") || !strings.Contains(h, "clear") {
		t.Errorf("%q", h)
	}
	if h := Hint(s, "slskdApiKey"); !strings.Contains(h, "clear") || strings.Contains(h, "bad") || strings.Contains(h, "envkey") {
		t.Errorf("%q", h)
	}
	if h := Hint(s, "incompleteDir"); !strings.Contains(h, "install") {
		t.Errorf("%q", h)
	}
}
