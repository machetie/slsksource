package config

import (
	"testing"
	"time"
)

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
