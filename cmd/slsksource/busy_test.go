package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sdk "github.com/braedonsaunders/ether/sdk/go"
	"github.com/machetie/slsksource/internal/search"
)

// A spent search budget is a wait, not a failure: over HTTP it must be a 429
// that names the wait. Every other error stays as it was.
func TestASpentBudgetAnswers429WithTheWait(t *testing.T) {
	var man sdk.Manifest
	if err := json.Unmarshal(manifestJSON, &man); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		err    error
		status int
		after  string
	}{
		"spent":   {search.ErrTooManySearches, http.StatusTooManyRequests, "42"},
		"failure": {errors.New("slskd answered 500"), http.StatusInternalServerError, ""},
		"answer":  {nil, http.StatusOK, ""},
	} {
		plugin := sdk.New(sdk.Definition{Manifest: man, Routes: sdk.Routes{
			SourceSearch: func(*sdk.Context, sdk.SourceSearchRequest) (sdk.SourceSearchResponse, error) {
				return sdk.SourceSearchResponse{Streams: []sdk.StreamItem{}}, searchError(tc.err)
			},
		}})
		rec := httptest.NewRecorder()
		sayRetryAfter(plugin, func() time.Duration { return 41200 * time.Millisecond }).ServeHTTP(rec,
			httptest.NewRequest(http.MethodGet, "/ether/search?query=artist+album&category=3000", nil))
		if rec.Code != tc.status || rec.Header().Get("Retry-After") != tc.after {
			t.Errorf("%s: %d, Retry-After %q: %s", name, rec.Code, rec.Header().Get("Retry-After"), rec.Body)
		}
	}
}
