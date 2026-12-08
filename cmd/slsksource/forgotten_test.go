package main

import (
	"errors"
	"net/http"
	"testing"

	sdk "github.com/braedonsaunders/ether/sdk/go"
)

func TestForgottenReleaseAnswers410(t *testing.T) {
	var re *sdk.RouteError
	if err := errForgotten("gone-id"); !errors.As(err, &re) || re.Status != http.StatusGone || re.Code != "gone" {
		t.Fatalf("want 410 gone, got %v", err)
	}
}
