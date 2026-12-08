package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	sdk "github.com/braedonsaunders/ether/sdk/go"
)

// checkTunnelPlayBase refuses to start in tunnel mode when no play address can
// be worked out: calls over the tunnel carry no usable Host, so a wildcard
// listen address needs SLSKSOURCE_PUBLIC_URL.
func checkTunnelPlayBase(tunnel bool, listen, public string, tls bool) error {
	if !tunnel {
		return nil
	}
	if _, err := playBaseFor(listen, public, "", tls); err != nil {
		return fmt.Errorf("paired with Ether (ETHER_URL is set) but %w", err)
	}
	return nil
}

// requestHostFor is the Host to build play links from: the calling request's
// in URL mode, none in tunnel mode (a tunnelled request has no usable Host).
func requestHostFor(tunnel bool, headers map[string]string) string {
	if tunnel {
		return ""
	}
	return hostOf(headers)
}

// connectEther dials Ether's tunnel (pairing first when a code is set) and
// keeps it up. A missing or refused pairing code is logged once and ends the
// attempt; the HTTP server keeps running either way. An unreachable Ether is
// retried every retry.
func connectEther(ctx context.Context, plugin *sdk.Plugin, etherURL, stateDir string, retry time.Duration) {
	for {
		handle, err := plugin.Start(ctx, sdk.ServeOptions{Mode: "tunnel", URL: etherURL, StateDir: stateDir})
		if err == nil {
			log.Printf("slsksource: paired with Ether at %s", etherURL)
			select {
			case <-ctx.Done():
				_ = handle.Close()
			case <-handle.Done:
				if ctx.Err() == nil {
					log.Printf("slsksource: the connection to Ether at %s ended and its saved credential is no longer accepted: press Pair in Ether (Plugins > SlskSource) and set a new ETHER_PAIRING_CODE", etherURL)
				}
			}
			return
		}
		msg := err.Error()
		switch {
		case strings.Contains(msg, "No credential"):
			log.Printf("slsksource: waiting for a pairing code: set ETHER_PAIRING_CODE (Ether > Plugins > SlskSource > Pair)")
			return
		case strings.Contains(msg, "rejected"):
			log.Printf("slsksource: Ether refused the pairing code in ETHER_PAIRING_CODE (%v): codes work once and expire, press Pair in Ether again and set the new code", err)
			return
		}
		log.Printf("slsksource: cannot reach Ether at %s (%v); trying again in %s", etherURL, err, retry)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}
