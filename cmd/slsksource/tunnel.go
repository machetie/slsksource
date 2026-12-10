package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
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

const pairingHashFile = "pairing-code.sha256"

func pairingCodeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// forgetCredentialForNewCode removes the saved credential when ETHER_PAIRING_CODE
// holds a code other than the one that last paired, so the SDK uses the new code
// (a saved credential would win over it). A code that already paired, left in the
// environment, leaves a working credential alone. It returns the code's hash, or ""
// when no code is set.
func forgetCredentialForNewCode(stateDir string) string {
	code := strings.TrimSpace(os.Getenv("ETHER_PAIRING_CODE"))
	if code == "" {
		return ""
	}
	hash := pairingCodeHash(code)
	if saved, err := os.ReadFile(filepath.Join(stateDir, pairingHashFile)); err == nil && strings.TrimSpace(string(saved)) == hash {
		return hash
	}
	if err := os.Remove(filepath.Join(stateDir, "credential")); err == nil {
		log.Printf("slsksource: ETHER_PAIRING_CODE is a new code: dropped the old saved pairing")
	} else if !os.IsNotExist(err) {
		log.Printf("slsksource: could not delete the old saved pairing in %s (%v); delete %s by hand", stateDir, err, filepath.Join(stateDir, "credential"))
	}
	return hash
}

// connectEther dials Ether's tunnel (pairing first when a code is set) and
// keeps it up. A missing or refused pairing code is logged once and ends the
// attempt; the HTTP server keeps running either way. An unreachable Ether is
// retried every retry.
func connectEther(ctx context.Context, plugin *sdk.Plugin, etherURL, stateDir string, retry time.Duration) {
	codeHash := forgetCredentialForNewCode(stateDir)
	for {
		handle, err := plugin.Start(ctx, sdk.ServeOptions{Mode: "tunnel", URL: etherURL, StateDir: stateDir})
		if err == nil {
			log.Printf("slsksource: paired with Ether at %s", etherURL)
			if codeHash != "" {
				if err := os.WriteFile(filepath.Join(stateDir, pairingHashFile), []byte(codeHash+"\n"), 0o600); err != nil {
					log.Printf("slsksource: could not remember the pairing code: %v", err)
				}
			}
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
