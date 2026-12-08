# SlskSource: notes for developers

Moved from the "For developers" section of the README.

- Build: `go build -o slsksource ./cmd/slsksource`. Tests: `go vet ./...` and `go test ./...` (the `internal/serve` tests model slow peers in real time and take several minutes).
- The manifest is `cmd/slsksource/manifest.json`, embedded in the binary. It declares the `stream_source` capability for music (Newznab category 3000) and the secret `slskdApiKey`.
- Routes: `GET /ether/search`, `GET /ether/files/{id}`, `GET /ether/open/{id}`, `GET /play/{id}/{n}`, `GET /ether/health`, `GET /manifest.json`. Calls under `/ether/` need the token when one is set (header `X-Ether-Plugin-Credential` or query `token`).
- Search: one query goes out as up to three Soulseek searches side by side. Releases are folders of one user, named "Artist - Album [FORMAT]". When a file is gone (every known peer sent nothing and no other copy exists), open answers HTTP 410 and Ether asks another source.
