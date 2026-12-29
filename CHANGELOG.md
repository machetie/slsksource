# Changelog

Built from the git log of branch `feat/parallel-alternates`. Dates are commit dates.
Only two deployed builds are known from outside this repository: 4b48fbc and c254b79.
Everything in between is grouped by day.

## 0.3.6 (2026-12-29)

- Search: with the search budget spent, SlskSource now answers 429 with `Retry-After` (until a search fits again) in place
  of 500. Ether counted each 500 as a failure and after a few reported "SlskSource isn't answering" and paused it.

## 0.3.5 (2026-12-14)

- Play: when the only copy of a file sits in the peer's queue, SlskSource now waits for it until the play's time budget
  ends, in place of giving up after about 9 s with HTTP 502. Seen live: the peer began to send one second after the
  give-up. It applies only when no other copy can be asked and no rescue search fits the time left; other cases are unchanged.

## 0.3.4 (2026-12-11)

- Docker with gluetun: `docker-compose.vpn.yml` now starts slskd only when gluetun is healthy and restarts slskd when
  `docker compose restart gluetun` or a full `docker compose up -d` restarts gluetun (`depends_on` with
  `condition: service_healthy` and `restart: true`; tested on Docker Compose v5.8.1). Before, slskd kept a dead network and
  searches failed until `docker compose restart slskd`. A restart Docker does by itself (a gluetun crash, `docker restart`) or
  recreating only gluetun is not covered: README troubleshooting has the one command.
- README: the "new account shares nothing, so peers refuse" claim is reworded. On a new account sharing nothing, 13 of 14 test
  downloads worked, so sharing is only a possible help, not a known cause.

## 0.3.3 (2026-12-11)

- The log at start-up and Health now say where play links point and which local host to allow in Ether (Plugins > SlskSource >
  Permissions), or that links follow the Host of Ether's request when no `SLSKSOURCE_PUBLIC_URL` is set.
- Health reports "attention" when Ether was handed play links more than 60 s ago and has opened none (usually the play host is
  not allowed in Ether's permissions, or Ether cannot reach it). It clears on the next `/play/` request.
- README troubleshooting: plays that never reach `/play/`, and SlskSource inside gluetun's network (`http://gluetun:7010`).

## 0.3.2 (2026-12-11)

- Fix for Docker installs showing "slskd answered 401" and "the downloads/incomplete folder ... cannot be read": the plugin page
  used to pre-fill the slskd address and folders with systemd defaults, and the first Save wrote them over the Docker settings.
  Now the address, API key and both folders start empty on the page, and empty means "use what this install was set up with"
  (the `SLSKSOURCE_*` values, then the built-in default). The API key is no longer required on the page when the install has one.
- Installs that already saved the old defaults heal themselves: a saved address or folder equal to the old pre-filled default
  is ignored when the install sets a different value (one log line says so).
- Health says where a failing value came from (plugin page or install) and what to do ("clear the field on the plugin page");
  the original wording ("the downloads folder ... cannot be read", "slskd answered 401 ...") is kept. The "settings saved" log
  line names both folders and whether the key came from the page or the install (never the key).
- Installer: no stale "fill in .env" message; the Docker next steps say the settings page needs nothing and which values to use;
  the login-timeout hint names a proxy or firewall; an existing slskd with `--hide socks5` now warns loudly and asks first.
- Docs: root or sudo, git, the release binary (Debian's Go is too old), Proxmox tun lines for gluetun, manual-install step 2
  (home folder and owner), outbound firewall ports as a troubleshooting row, "share something" for downloads that fail on
  a new account, and the Docker update command with its compose files.

## 0.3.1 (2026-12-11)

- Guided installer `scripts/install.sh` (one command, also as `bash <(curl ...)`): Docker or systemd; Ether on this machine,
  in Docker bridge mode or on another machine; package (pairing) or by address; Soulseek login; hide your address with a
  gluetun VPN, a SOCKS5 proxy (systemd: with an nftables kill switch and `slskd-proxy-pick`) or nothing; sharing; download
  retention. Prints the next steps for Ether. `--dry-run`, `--uninstall`, `--non-interactive`.
- `scripts/lib.sh`: helpers shared by `install.sh`, `setup.sh` and `make-env.sh`.
- `deploy/`: `slskd.yml.example`, `slskd.service`, SOCKS5 kill switch (`slskd-killswitch.nft.example` + unit),
  `slskd-proxy-pick.sh` + drop-in.
- Docker add-ons: `docker-compose.vpn.yml` + `vpn.env.example` (gluetun), `docker-compose.socks5.yml`,
  `docker-compose.ether-network.yml` (Ether in Docker bridge mode). `docker-compose.yml` passes the pairing variables.
- A new `ETHER_PAIRING_CODE` replaces the saved pairing: the service drops its old credential when the code differs
  from the one that last paired (`pairing-code.sha256` in the state folder); a used code left in the env changes nothing.
- README rewritten as a short friend guide; manual routes in `docs/manual-install.md`, reference in `docs/reference.md`,
  including how Ether's own outbound proxy relates to slskd.
- Review fixes (live since 2026-12-11): one deadline per press in the fallback, no blocking revive on open, spare entries
  stay in use, old failures forgotten when a user returns; an unknown download state is not a refusal; `Store.Add`
  recomputes Lossless; zero-size copies handled.

## 0.3.0 (2026-12-08)

- Package install with pairing: `ETHER_URL` (or `SLSKSOURCE_ETHER_URL`) and `ETHER_PAIRING_CODE` make the service dial Ether's tunnel
  and pair; the credential is saved in the state folder and reused after a restart. The HTTP server keeps running, so the
  add-by-address route is unchanged. With `ETHER_URL` set, a wildcard listen address needs `SLSKSOURCE_PUBLIC_URL`.
- The manifest has a `sidecar` block (download, command, docs) and `repo`.
- `scripts/setup.sh --ether-url URL --pairing-code CODE` installs for the package route and waits for the pairing;
  `--uninstall` also removes the saved credential.
- CI builds the `.etherpkg` (`scripts/pack-etherpkg.sh`, stock Ether 0.3.32 CLI checked by sha256) and the release attaches it.

## 0.2.0 (unreleased)

- README now leads with the script route, Docker second (using `scripts/make-env.sh`), the by-hand route last; developer notes moved to `docs/development.md`.
- Removed the nine unused timing and budget process options (`SLSKSOURCE_FIRST_ANSWER`, `_SEARCH_WAIT`, `_SEARCH_QUIET`, `_CACHE_TTL`, `_SEARCH_BUDGET`, `_SEARCH_WINDOW`, `_ALT_START_AFTER`, `_ALT_PARALLEL`, `_PRESS_BUDGET`). The built-in values they defaulted to are unchanged; a set variable is ignored with one warning line at start.
- `slsksource --version` prints the version and exits without starting the server.
- CI (`go vet`, `go test`) on pull requests and pushes to `main`; a release workflow builds static linux amd64 and arm64
  binaries with a sha256 file when a tag `v*` is pushed.
- Fixes found in a bug hunt:
  - A finished file whose size differs from the size announced in the search is used and sent whole, instead of failing the play (911ea56).
  - A substitute copy chosen by the fallback is kept for 5 minutes and gives way to the finished file; seeking needs a copy of the same size (789802d).
  - Play links use `SLSKSOURCE_PUBLIC_URL` when set, else the listen address, else the Host the request used for a wildcard listen; they never contain `0.0.0.0` (ca84284).
  - A corrupt `releases.json` is kept as `releases.json.corrupt-<time>` and logged as an ERROR, instead of being silently dropped (172050a).
  - A wrong slskd API key and a slskd URL without `http://` give clear messages; a bad `fileIndex` answers 400 (d9f6360).
  - The lookup of a finished file remembers the path it found and rescans at most every 2 s while a partial file is arriving (8e51bc4).
  - The learned real size and the cached finished path are kept per user and path, so two peers sharing a file name no longer mix (9d0c7be).
  - The cached finished file is re-checked with Lstat, so a symlink swapped in afterwards is not served (f48e67a).
  - Play links prefer the request's Host header; `X-Forwarded-Host` is accepted only as a plain host[:port] (698863d).
- A file counts as a finished download only when its size is above 0 and equals a known expected size; an empty
  file created before it is filled no longer ends a play in 502.
- `/ether/open/{id}` without a file on a multi-file release answers 400, not 500.
- `scripts/setup.sh` passes the slskd key and the token to curl on stdin (not visible in `ps`), `--uninstall` removes the
  service user and state folder only if the script created them, and a foreign unit file is kept as `.bak`.
- docker-compose pins slskd to 0.26.2.
- Known limitation: a file that is created in place and grows without its folder's modification time changing is not
  found until the folder changes (a remembered miss is trusted for an unchanged folder).
- Known limitations: an old partial file is still served before the new download has delivered data (unchanged from 0.1.0).
- Setup script `scripts/setup.sh`, Dockerfile, docker-compose and `.env.example` for friends; README rewritten.
- Changes listed below under the former "Unreleased" heading.

## Former Unreleased (branch `fix/no-data-peers`)

- A peer that took a download and sent nothing is remembered per peer and file for 10 minutes; the cool-down answers
  only when every source of the file is dead, so an untried alternate is never blocked by it.
- One total budget per press (`SLSKSOURCE_PRESS_BUDGET`, 20 s): copies, rescue searches and finds draw on it, until the first byte is sent; after that, and for reads from the middle of the file, it no longer
  applies and a failing source recovers as before. With the budget spent a copy is skipped ("no time left for
  another copy"), not started with a sliver of time.
- `/ether/open` answers 410 `gone` when every source is dead and a search found no other copy (Ether then asks
  another source in the same press); `/play` and transient states stay 502.

## c254b79 (2026-12-02; live since 2026-12-03)

- Alternate peers are tried side by side: when the source in use has sent nothing 3 s
  after slskd took the request, the next copy is asked too (2 at once); the first to
  deliver bytes wins, the others are cancelled.
- New process options `SLSKSOURCE_ALT_START_AFTER` (3 s) and `SLSKSOURCE_ALT_PARALLEL` (2).

## 4b48fbc (2026-11-29; deployed 2026-11-29)

- The move of a finished file by slskd no longer counts against a user at the open
  limit or the stall exits.
- Search: a comma list in a file name is judged as a genre shelf or an artist more
  carefully (exact genre phrases, generic parts, plain English words), and comma-named
  artists match as a unit.
- Serve: test fixes for a finished download during a seek.

## 2026-11-28

- Another copy of a song plays when the first cannot be had, whatever its format or
  size. Only the same recording by the same artist counts; guest and remaster tags do
  not make another song; never a second copy once bytes were sent; an open sees the
  same copy a play would.
- Alternates must name the known artist; stricter checks for covers and versions
  (live, remix, acapella, language versions).
- A search that Ether cancelled is no error.
- A file already queued by a user in slskd counts as the attempt, not a refusal.

## 2026-11-27

- Serve: the first byte is looked for again after slskd's answer before a source is
  given up on; the stall rule judges the source's own silence.

## 2026-11-26

- 0.1.0: answers Ether's music searches (category 3000) from Soulseek through slskd.
- Searches: one query goes out as several variants side by side, with 5 s of quiet before
  a search is complete; a refused search is retried; a search budget keeps the account
  from being banned; every search slskd never started is refunded; slskd being logged
  out fails new searches at once for 5 s.
- Answers: come from a growing cached result within Ether's wait, never empty while a
  search runs; releases are named from folder and file evidence; large folders are cut
  down to the files the query is about; a rescue search finds other users with a file.
- Playing: a file is fetched from another user when the first cannot be reached; a
  failing file cools down (60 s, doubling to 10 min); idle plays are pruned.
- Library: stable file indexes, majority-lossless detection, bounded store, natural
  order; the release store is flushed at shutdown.
