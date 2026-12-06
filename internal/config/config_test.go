package config

import (
	"bytes"
	"log"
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
