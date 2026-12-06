package config

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"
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

func TestSearchTimingComesFromTheEnvironmentAndDefaultsToZero(t *testing.T) {
	p := LoadProcess()
	if p.FirstAnswer != 0 || p.SearchBudget != 0 || p.BudgetWindow != 0 || p.CacheTTL != 0 {
		t.Fatalf("unset means the search package's defaults: %+v", p)
	}
	t.Setenv("SLSKSOURCE_FIRST_ANSWER", "2.2s")
	t.Setenv("SLSKSOURCE_SEARCH_WAIT", "8")
	t.Setenv("SLSKSOURCE_SEARCH_QUIET", "nonsense")
	t.Setenv("SLSKSOURCE_CACHE_TTL", "3m")
	t.Setenv("SLSKSOURCE_SEARCH_BUDGET", "30")
	t.Setenv("SLSKSOURCE_SEARCH_WINDOW", "300")
	p = LoadProcess()
	if p.FirstAnswer != 2200*time.Millisecond || p.SearchWait != 8*time.Second || p.SearchQuiet != 0 ||
		p.CacheTTL != 3*time.Minute || p.SearchBudget != 30 || p.BudgetWindow != 300*time.Second {
		t.Errorf("%+v", p)
	}
}

func TestAnEnvironmentValueThatIsNotUnderstoodFallsBackToTheDefaultAndSaysSo(t *testing.T) {
	for _, bad := range []string{"nonsense", "1e10", "Inf", "-Inf", "NaN", "9e9", "-5", "0", "99999h", "2,5s", "3 s"} {
		out := logged(t)
		t.Setenv("SLSKSOURCE_FIRST_ANSWER", bad)
		p := LoadProcess()
		if p.FirstAnswer != 0 {
			t.Errorf("%q: the default is selected, got %s", bad, p.FirstAnswer)
		}
		if l := out.String(); !strings.Contains(l, "SLSKSOURCE_FIRST_ANSWER") || !strings.Contains(l, bad) || !strings.Contains(l, "default") {
			t.Errorf("%q: log names the variable, the value and the default: %q", bad, l)
		}
	}
	out := logged(t)
	t.Setenv("SLSKSOURCE_FIRST_ANSWER", "")
	LoadProcess()
	if out.Len() != 0 {
		t.Errorf("an unset variable is not a complaint: %q", out)
	}
}

func TestEachSearchSettingHasBounds(t *testing.T) {
	type c struct {
		env      string
		low, hi  string
		get      func(Process) float64
		lowWant  float64
		highWant float64
	}
	sec := func(d time.Duration) float64 { return d.Seconds() }
	for _, k := range []c{
		{"SLSKSOURCE_FIRST_ANSWER", "0.2", "10", func(p Process) float64 { return sec(p.FirstAnswer) }, 0.2, 10},
		{"SLSKSOURCE_SEARCH_WAIT", "1", "60", func(p Process) float64 { return sec(p.SearchWait) }, 1, 60},
		{"SLSKSOURCE_SEARCH_QUIET", "0.5", "30", func(p Process) float64 { return sec(p.SearchQuiet) }, 0.5, 30},
		{"SLSKSOURCE_CACHE_TTL", "5", "1h", func(p Process) float64 { return sec(p.CacheTTL) }, 5, 3600},
		{"SLSKSOURCE_SEARCH_BUDGET", "1", "200", func(p Process) float64 { return float64(p.SearchBudget) }, 1, 200},
		{"SLSKSOURCE_SEARCH_WINDOW", "10", "1h", func(p Process) float64 { return sec(p.BudgetWindow) }, 10, 3600},
		{"SLSKSOURCE_PRESS_BUDGET", "5", "28", func(p Process) float64 { return sec(p.PressBudget) }, 5, 28},
	} {
		logged(t)
		t.Setenv(k.env, k.low)
		if got := k.get(LoadProcess()); got != k.lowWant {
			t.Errorf("%s=%s: %v", k.env, k.low, got)
		}
		t.Setenv(k.env, k.hi)
		if got := k.get(LoadProcess()); got != k.highWant {
			t.Errorf("%s=%s: %v", k.env, k.hi, got)
		}
		for _, bad := range []string{"0.01", "100000", "1e10", "Inf", "NaN", "abc"} {
			out := logged(t)
			t.Setenv(k.env, bad)
			if got := k.get(LoadProcess()); got != 0 || !strings.Contains(out.String(), k.env) {
				t.Errorf("%s=%s: default and a log line expected, got %v %q", k.env, bad, got, out)
			}
		}
		t.Setenv(k.env, "")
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
