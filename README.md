# SlskSource

An Ether `stream_source` plugin that finds music on Soulseek through your own
[slskd](https://github.com/slskd/slskd) when no other source has it. It answers
Ether's music searches (Newznab category 3000) with one release per user folder,
and serves the chosen track while slskd is still downloading it.

It is built like RuSource: a small Go service beside Ether, added to Ether by its
manifest URL over HTTPS.

## What it needs

- slskd, logged in to Soulseek, with an API key.
- Read access to slskd's downloads and incomplete folders (the service runs in the
  `slskd` group).
- Ether with `stream_source` plugin support, and a music plugin that plays releases
  answered by a source plugin. (The minimum Ether version is not pinned by this
  repository; it has run on Ether 0.3.29.)

## How a play goes

1. Ether calls `GET /ether/search?query=...&category=3000`. SlskSource runs up to
   three Soulseek searches side by side (the query as typed or as plain words, a
   wider one without edition words, one without bracketed text and "feat." credits)
   and answers with the folders that hold audio files, named "Artist - Album [FORMAT]".
   The answer is whatever has arrived after 2.5 s (a design choice); the
   search goes on in the background and the same query asked again (within 2
   minutes) is answered from the same growing result, never by a second search.
   When the query names a track, a large or loose folder is cut down to the files
   that match it. Background searches (`purpose=warmup` and the like) are answered
   with nothing and never reach Soulseek.
2. `GET /ether/files/{id}` lists a release's files.
3. `GET /ether/open/{id}?fileIndex=N` asks slskd for the file and answers a
   `/play/{id}/N` address at once.
4. `GET /play/{id}/N` sends the bytes: from the finished file if slskd has it, and
   otherwise from the file slskd is writing, waiting for the bytes still to come.

## Settings

Entered in Ether under Plugins > SlskSource. Ether sends them to the service over
HTTPS (`POST /ether/configure`); the service keeps the last good set in
`settings.json` in its state directory (mode 0600), so they survive a restart.

| Setting | Default | Meaning |
| --- | --- | --- |
| `slskdUrl` | `http://127.0.0.1:5030` | Address of slskd. A trailing `/` is removed. |
| `slskdApiKey` | none (required) | An API key from slskd's configuration. Stored as an Ether secret. |
| `downloadsDir` | `/var/lib/slskd/downloads` | slskd's finished-downloads folder (full path). |
| `incompleteDir` | `/var/lib/slskd/incomplete` | slskd's unfinished-downloads folder (full path). |
| `losslessOnly` | off | Answer with releases that hold a lossless file only. |
| `maxResults` | `30` | Most releases to answer a search with, 5 to 100 (outside that: 30). |

Without TLS Ether cannot deliver settings. Then the service reads them from
`SLSKSOURCE_SLSKD_URL`, `SLSKSOURCE_SLSKD_API_KEY`, `SLSKSOURCE_DOWNLOADS_DIR`,
`SLSKSOURCE_INCOMPLETE_DIR`, `SLSKSOURCE_LOSSLESS_ONLY` (`true`, `1`, `yes` or `on`)
and `SLSKSOURCE_MAX_RESULTS`. Saved settings win over these.

## Process options

Set in the service's environment (`/etc/slsksource/slsksource.env`, see
`deploy/slsksource.env.example`). Ether cannot set them.

| Variable | Default | Meaning |
| --- | --- | --- |
| `SLSKSOURCE_LISTEN` | `127.0.0.1:7010` | Address the service listens on. |
| `SLSKSOURCE_TLS_CERT` | none | TLS certificate file. With the key, the service speaks HTTPS; without them it speaks plain HTTP. |
| `SLSKSOURCE_TLS_KEY` | none | TLS key file. |
| `SLSKSOURCE_STATE_DIR` | `/var/lib/slsksource` | Holds `settings.json` and `releases.json` (the release store). |

`SLSKSOURCE_MODEL_SEEDS` only widens a randomized test; ignore it in production.

## Search timing and budget

Also set in the service's environment (a duration such as `2.5s` or `2m`, or plain
seconds). Unset means the default.

| Variable | Default | Meaning |
| --- | --- | --- |
| `SLSKSOURCE_FIRST_ANSWER` | `2.5s` | How long a request waits before it answers with what has arrived. |
| `SLSKSOURCE_SEARCH_WAIT` | `6s` | How long one Soulseek search runs at most (it goes on after the first answer). |
| `SLSKSOURCE_SEARCH_QUIET` | `5s` | Quiet time without a new response before slskd calls a search complete. |
| `SLSKSOURCE_CACHE_TTL` | `2m` | How long a query's result is reused. |
| `SLSKSOURCE_SEARCH_BUDGET` | `24` | Searches sent to slskd per window; the network bans heavy searchers. |
| `SLSKSOURCE_SEARCH_WINDOW` | `220s` | The window of the budget. |
| `SLSKSOURCE_ALT_START_AFTER` | `3s` | When the source in use has sent nothing this long after slskd took the request, the next alternate peer is asked as well (0.5 s to 30 s; no effect at or above the 9 s first-byte wait). |
| `SLSKSOURCE_ALT_PARALLEL` | `2` | Peers asked at once for one file (1 to 5); the first to deliver bytes wins and the others are cancelled. `1` asks one at a time. |
| `SLSKSOURCE_PRESS_BUDGET` | `20s` | Total time one press may spend waiting for the first byte across all copies, rescue searches and finds (5 s to 28 s; leaves Ether room inside its 30 s open limit). The budget ends with the first bytes sent: a stream that has begun, and a read from the middle of the file, are not bound by it. |

Only searches that reach slskd count against the budget; answers from the cache are
free. A search that slskd did not start (refused with 429 or 409, any other error
on starting it, or not reachable) is given back; a search it accepted is never given
back. While slskd answers that it is not connected to Soulseek, new searches fail at
once for 5 s without asking it again.

Each setting has bounds: `SLSKSOURCE_FIRST_ANSWER` 0.2 s to 10 s, `_SEARCH_WAIT` 1 s to
60 s, `_SEARCH_QUIET` 0.5 s to 30 s, `_CACHE_TTL` 5 s to 1 h, `_SEARCH_BUDGET` 1 to 200,
`_SEARCH_WINDOW` 10 s to 1 h. A value that is not understood, not finite or out of
range is logged (variable, value) and the default is used.

## Ether setup

The manifest is `cmd/slsksource/manifest.json` (embedded in the binary). Its main
fields: id `community.slsksource`, version `0.1.0`, `runtime.kind` `remote`, capability
`stream_source`, source class `direct`, search category `3000`, health check every
`60s`, and one permission: the secret `slskdApiKey`. It asks for no network or folder
permission.

A remote plugin is a service that runs on its own; Ether does not start it.

1. Run the service (see "Install, deploy and roll back") with TLS certificate and key
   set, so that Ether can deliver its settings.
2. In Ether, add the plugin by its manifest URL on that service
   (`https://<SLSKSOURCE_LISTEN address>/...`; use the URL Ether's "add plugin" dialog asks for).
3. Open Plugins > SlskSource, enter the settings, and press Test. It checks that slskd
   is logged in to Soulseek and that both folders can be read.
4. After a deploy that changes the manifest version, press "Check for update".

Loopback: the service listens on `127.0.0.1` by default (`SLSKSOURCE_LISTEN`), and the
`/play/...` address it gives Ether has that host. Ether blocks loopback hosts for the
host's own fetches unless the plugin is granted the local host. Whenever the service
listens on loopback, the Ether grant for local host `127.0.0.1` (`localHosts: ["127.0.0.1"]`
in the plugin's permissions) is required, not optional; without it Ether blocks the
`/play/...` address. Alternatively have the service listen on an address Ether is
allowed to reach.

## slskd requirements

- A running slskd, logged in to Soulseek (the health check reports it when it is not).
- An API key in slskd's configuration, with the rights to search and download.
- slskd's downloads and incomplete folders readable by the service user (the unit adds
  the `slskd` group). Plays are served from the file slskd is writing, so both folders
  must be on the same machine.
- Soulseek's own rules apply: a heavy searcher gets banned, so keep the search budget
  low. The searches and downloads are made with your Soulseek account.
- The slskd version this build was tested against is not recorded in the repository.

## How search works in this build

- One query goes out as up to three Soulseek searches at once: as typed, a folded or
  wider form, and one without edition words and bracketed text.
- A search runs at most 6 s (`SEARCH_WAIT`), and slskd calls it complete after 5 s
  without a new response (`SEARCH_QUIET`).
- The first answer goes to Ether after 2.5 s (`FIRST_ANSWER`) with what has arrived. The
  search goes on in the background; the same query asked again within 2 minutes
  (`CACHE_TTL`) gets the grown result and starts no new search.
- Releases are ranked by how well the files match the query; lossless folders (most
  files lossless) get a bonus, free upload slots and short queues count for more, and a
  long queue costs at most 40 points. `losslessOnly` drops the rest.
- When a play does not start, other users' copies of the same file are tried. If the
  source in use has sent nothing 3 s after slskd took the request, the next copy is asked
  too (up to 2 at once). The first to deliver bytes wins and the others are cancelled.
  One source gets 9 s for its first byte; one request waits 25 s in all.
- A file whose uploaders all failed is left alone for 60 s, doubling up to 10 min.

## Known limits

- The first answer is fixed by the search timing: about 2.5 s at least, and a search
  that is still young gives few releases. A search that needs the full wait takes about
  5 to 6 s.
- A play fails when every peer rejects the request, goes offline, or sends nothing
  (no first byte within the limits above). Ether is then told the source is
  unavailable and picks another.
- The search budget (24 searches per 220 s) can run out; further searches fail until it
  refills.
- The manifest asks for music only (category 3000), which is how search stays music-only; stream requests for films and episodes get an empty answer.

## Install, deploy and roll back

Build: `go build -o slsksource ./cmd/slsksource` (Go version from `go.mod`).

Install on a Linux host with systemd:

1. Create user `slsksource` and add the `slskd` group as a supplementary group. Create
   the state directory the unit writes to (`ReadWritePaths=/var/lib/slsksource`, also the
   default `SLSKSOURCE_STATE_DIR`): `install -d -o slsksource -g slsksource /var/lib/slsksource`.
   Without it the unit fails to start.
2. Copy the binary to `/usr/local/bin/slsksource`.
3. Copy `deploy/slsksource.service` to `/etc/systemd/system/` and
   `deploy/slsksource.env.example` to `/etc/slsksource/slsksource.env`; put the TLS
   certificate and key in `/etc/slsksource/`.
4. `systemctl enable --now slsksource`.

Deploy a new build: keep the old binary beside the new one as `slsksource.<commit>`,
copy the new one in by writing `slsksource.new` and renaming it over the binary, then
`systemctl restart slsksource`. Settings, the env file and the certificate are not
touched. A restart only interrupts plays that are in progress.

Roll back: copy the earlier `slsksource.<commit>` over the binary the same way and
restart.

Health check: Ether's plugin page shows the plugin's health (polled every 60 s) and the
Test button. Each is "Ready" only when settings have arrived, slskd is logged in to
Soulseek, and both folders can be read.

## Tests

```sh
go vet ./...
go test ./...
```

The `internal/serve` tests model slow peers in real time and take several minutes.
Set `SLSKSOURCE_MODEL_SEEDS=<n>` to run the randomized model test with more seeds.

License: GPL-3.0-only.

## When a file is gone

SlskSource remembers, for 10 minutes, each peer that took a download of a file and sent nothing (per peer and per
file: the same peer's other files are still asked). When every known source of a file is dead and no other copy is
known, `/ether/open` answers HTTP 410 `gone` (one log line: `open <file>: gone (<reason>)`); Ether treats 404/410
from open as a refusal and asks another source in the same press. A search that merely failed, was skipped (no time
left, nothing to search for) or was busy, a pass in which slskd refused a request (HTTP 5xx), slskd's transient states
and the `/play` route stay 502. A peer that only lost a race to a parallel alternate, a download we cancelled, or a
request the listener cut short is not marked dead.
