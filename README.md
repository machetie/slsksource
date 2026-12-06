# SlskSource

## What this is

SlskSource is a small program that runs next to Ether. When your Music plugin cannot find an album anywhere else, SlskSource looks for it on Soulseek (a peer-to-peer network where people share music) through slskd (a Soulseek client that runs in the background), and Ether plays it while it downloads.

This is an unofficial project. It is not affiliated with Soulseek or slskd.

## What you need

- A Linux machine with systemd (Debian, Ubuntu and similar), or Docker. The machine that runs slskd.
- Ether, already running, with Plex set up. Ether must be able to reach this machine.
- A Soulseek account. It is free: slskd creates it the first time you log in with a new name and password.
- slskd, logged in to Soulseek, with an API key (a password that lets SlskSource use slskd). The Docker route below sets up slskd for you.
- A Music plugin build that plays releases from source plugins like this one. The stock Music plugin 0.3.3 does not do this yet; the person who gave you this plugin gives you that package too (a change for the official Music plugin is prepared).
- For the script route: `curl`, and either a ready-made `slsksource` program file or Go (the version named in `go.mod`) to build it.

slskd and SlskSource must run on the same machine, because SlskSource plays the file slskd is still writing.

## Setup in 5 steps

### Route A: the script (Linux with systemd)

1. Install slskd and log it in to Soulseek. The slskd project documents how: <https://github.com/slskd/slskd>. Its documented routes are Docker and a downloaded program file. This repository does not install slskd for you. (If you prefer Docker for everything, use Route B instead.)
2. In slskd's web page, make an API key, or set one in its configuration (`web.authentication.api_keys` in `slskd.yml`, or the `SLSKD_API_KEY` setting). Keep it for step 4.
3. Get this repository onto the machine (`git clone`, or unpack the download). Put the `slsksource` program file next to it, or have Go installed so the script can build one.
4. Run the script as root:

   ```sh
   sudo ./scripts/setup.sh
   ```

   It looks for slskd, asks for its address and API key (what you type for the key is hidden), asks where slskd keeps its downloads, makes a random token, installs and starts the service, and checks that it answers. Running it twice is safe: it keeps your token and settings.
5. The script ends by printing one address that looks like `http://127.0.0.1:7010/manifest.json?token=...`. Paste it into Ether (see "Add it to Ether").

Useful script options: `--binary PATH` (use a ready program file), `--ether-host ADDRESS` (Ether runs on another machine), `--non-interactive`, `--uninstall`. Run `./scripts/setup.sh --help` for all of them.

### Route B: Docker

This starts slskd and SlskSource together. You need Docker with the compose plugin. The compose file pins slskd to the released version `0.26.2` (not `latest`); raise it on purpose when you want a newer slskd.

1. Copy the settings file and fill it in:

   ```sh
   cp .env.example .env
   chmod 600 .env
   nano .env
   ```

   Fill in your Soulseek name and password, the slskd API key, the slskd web password and the SlskSource token. The file explains how to make each one. Set `SLSK_UID` and `SLSK_GID` to the output of `id -u` and `id -g`.
2. Make the folders the containers share, as your own user:

   ```sh
   mkdir -p data/slskd data/downloads data/incomplete data/slsksource
   ```

3. Start both:

   ```sh
   docker compose up -d --build
   ```

4. Check that both run: `docker compose ps`, then `curl http://127.0.0.1:7010/manifest.json`.
5. The address for Ether is `http://127.0.0.1:7010/manifest.json?token=YOUR-TOKEN` (the token you put in `.env`). If Ether runs on another machine, see the notes in `.env.example`.

The Docker route shares nothing on Soulseek: `docker-compose.yml` lists no shared folders.

### Route C: by hand

1. Build the program: `go build -o slsksource ./cmd/slsksource`.
2. Create a user and the folders, and install the program:

   ```sh
   sudo useradd --system --no-create-home --shell /usr/sbin/nologin slsksource
   sudo install -d -o slsksource -g slsksource -m 700 /var/lib/slsksource
   sudo install -d -m 755 /etc/slsksource
   sudo install -m 755 slsksource /usr/local/bin/slsksource
   ```

3. Make the settings file `/etc/slsksource/slsksource.env` (mode 600, see `deploy/slsksource.env.example` and the table below). It needs at least `SLSKSOURCE_TOKEN`, `SLSKSOURCE_SLSKD_URL`, `SLSKSOURCE_SLSKD_API_KEY`, `SLSKSOURCE_DOWNLOADS_DIR` and `SLSKSOURCE_INCOMPLETE_DIR`.
4. Let the service user read slskd's download folders (add it to the group that owns them: `sudo usermod -aG GROUP slsksource`).
5. Copy `deploy/slsksource.service` to `/etc/systemd/system/`, change its `SupplementaryGroups=` line to that group (or delete the line), then `sudo systemctl enable --now slsksource`.

## Why settings come from the env file

Ether only sends a plugin its settings over HTTPS (a secure address). This setup uses plain HTTP on your own machine, so the settings are read from the env file instead, and the Ether settings page for SlskSource cannot change them. To change a setting, edit the env file (or run the script again) and restart the service. If you do set up HTTPS (`SLSKSOURCE_TLS_CERT` and `SLSKSOURCE_TLS_KEY`), Ether saves the settings you type in its plugin page, and those saved settings win over the env file.

## Add it to Ether

1. In Ether, open Plugins and choose Add plugin.
2. Paste the address the script printed (it ends in `?token=` and a long string). Switch on "Allow local network address" in the Add plugin dialog: without it Ether 0.3.30 refuses an address on your own network and only says "Something went wrong". Confirm.
3. Open SlskSource in the plugin list and go to its permissions ("On your network"). Allow the local host `127.0.0.1`. In a clean test with Ether 0.3.30 the health check showed Ready without this, so it is not needed to add the plugin. It may still be needed for play links that point to this machine, so allow it when SlskSource and Ether run on the same machine. Skip this step if SlskSource listens on another address.
4. Press Test on the SlskSource page, or wait a minute for the health check. It should say Ready.
5. Make sure your Music plugin is a build that plays releases from source plugins (the package from the person who gave you this plugin; the stock Music plugin 0.3.3 does not yet).

The token in the address is a password. Anyone who has it can use your SlskSource. Do not post the address.

The token does not protect the play links (`/play/...`). They only serve files of releases the plugin has already listed, and the ids are not secret (they are derived from the Soulseek user and folder name), so anyone who can reach the port and knows a listed release can stream it. So do not expose port 7010 to the internet; keep it on your own network (the default only listens on this machine).

## Is it working?

- The service answers: `curl http://127.0.0.1:7010/manifest.json` prints some JSON.
- The health check: `curl -H "X-Ether-Plugin-Credential: YOUR-TOKEN" http://127.0.0.1:7010/ether/health` prints `"status":"ok"` when slskd is logged in to Soulseek and both folders can be read. The same check shows in Ether as Ready.
- A search without Ether: `curl -H "X-Ether-Plugin-Credential: YOUR-TOKEN" "http://127.0.0.1:7010/ether/search?query=ARTIST%20ALBUM&category=3000"` prints the releases it found.
- Ether's log may warn `plugin configuration requires TLS` when it delivers settings. That is harmless: SlskSource reads its settings from its env file.
- The log: `journalctl -u slsksource -n 30` (Docker: `docker compose logs slsksource`). A search shows a line `search "..."`.
- A real test: in the Music plugin, search for an album that your other sources do not have. A first search can take 5 to 6 seconds.

## Something is wrong

| What you see | Likely cause | What to do |
| --- | --- | --- |
| Ether says "Something went wrong" when you add the address | "Allow local network address" is off in the Add plugin dialog | Turn it on and add the plugin again. |
| After `--uninstall` Ether shows the plugin as an error (`remote: plugin request failed`) | The service is gone, the plugin is still listed | Remove the plugin in Ether. |
| The script says slskd "refused the API key" | Wrong key, or the key has the wrong rights | Copy the key again from slskd's configuration. It must be allowed to search and download. |
| The script says "nothing answered at ..." | Wrong address, or slskd is not running | Open the slskd address in a browser. Docker: `docker compose ps`. The address needs `http://` at the start. |
| Health says "slskd is not logged in to Soulseek" | Wrong Soulseek name or password, or Soulseek is down | Fix the login in slskd's web page and wait a minute. |
| Health says a folder "cannot be read" | Wrong folder path, or the service user cannot open it | Use the full path of slskd's downloads and incomplete folders. Give the service user the group that owns them, then run the script again. |
| Ether says the plugin is blocked or the play link fails | The grant for `127.0.0.1` is missing, or the address is wrong | Allow the local host `127.0.0.1` in the plugin's permissions. When Ether runs on another machine, set `SLSKSOURCE_PUBLIC_URL`. |
| Ether says "unauthorized" (HTTP 401) | The token in the address is missing or wrong | Add the plugin again with the exact address the script printed. |
| Searches find nothing | A rare album, or the search budget is used up, or slskd is not logged in | Try a more common album. Wait a few minutes. Check the health line above. |
| The first play is slow | A search takes about 5 to 6 seconds, and a slow peer takes up to 20 seconds to start sending | Wait. SlskSource asks a second peer when the first stays silent. Slow starts are normal on Soulseek. |
| The script says settings from a saved file win | `settings.json` in the state folder holds old settings | Delete `/var/lib/slsksource/settings.json` and restart the service. |

## Sharing

slskd is a Soulseek client. On Soulseek people share folders with each other. slskd shares only the folders listed under `shares` in its own configuration (the slskd documentation says the list is empty by default). SlskSource never changes that list. If your downloads folder is on it, other people can fetch what you downloaded. To share nothing extra, keep the downloads and incomplete folders off the list. Be aware that some Soulseek users do not send files to people who share nothing, so a few downloads may be slower. The choice is yours, in slskd.

## Settings reference

The script and the Docker route write these for you. Set them in the env file (`/etc/slsksource/slsksource.env`; Docker: `docker-compose.yml` and `.env`). The service reads them when it starts. A value that is not understood or out of range is logged and the default is used. Time values look like `2.5s` or `2m`, or plain seconds.

| Variable | Default | Meaning |
| --- | --- | --- |
| `SLSKSOURCE_SLSKD_URL` | `http://127.0.0.1:5030` | Address of slskd. |
| `SLSKSOURCE_SLSKD_API_KEY` | none (required) | slskd API key. |
| `SLSKSOURCE_DOWNLOADS_DIR` | `/var/lib/slskd/downloads` | slskd's finished downloads (full path). |
| `SLSKSOURCE_INCOMPLETE_DIR` | `/var/lib/slskd/incomplete` | slskd's unfinished downloads (full path). |
| `SLSKSOURCE_LOSSLESS_ONLY` | off | `true`, `1`, `yes` or `on`: answer only with folders that hold lossless files. |
| `SLSKSOURCE_MAX_RESULTS` | `30` | Most releases per search, 5 to 100. |
| `SLSKSOURCE_LISTEN` | `127.0.0.1:7010` | Address and port the service listens on. |
| `SLSKSOURCE_TOKEN` | none | Password that every call from Ether must carry (the `?token=` in the plugin address). Without it, only the same machine may save settings, and anyone who can reach the port can search and start downloads. Always set it when the service listens on more than loopback. |
| `SLSKSOURCE_PUBLIC_URL` | none | The address Ether uses to reach the service, for example `http://192.168.1.20:7010` (must start with `http://` or `https://`; the service refuses to start on anything else). When set, it is used for every play link. When not set, play links use the listen address if it names a host, and for a wildcard listen (`0.0.0.0`, `[::]` or just a port) the host the request from Ether arrived with. Set it when Ether reaches the service through another name or address than the one the service listens on, for example in Docker. |
| `SLSKSOURCE_STATE_DIR` | `/var/lib/slsksource` | Where `settings.json` and `releases.json` (the list of found releases) live. |
| `SLSKSOURCE_TLS_CERT` | none | TLS certificate file. With the key, the service speaks HTTPS and Ether can deliver settings. |
| `SLSKSOURCE_TLS_KEY` | none | TLS key file. |
| `SLSKSOURCE_FIRST_ANSWER` | `2.5s` | How long a search waits before answering with what has arrived (0.2s to 10s). |
| `SLSKSOURCE_SEARCH_WAIT` | `6s` | The longest one Soulseek search runs (1s to 60s). |
| `SLSKSOURCE_SEARCH_QUIET` | `5s` | Quiet time before slskd calls a search done (0.5s to 30s). |
| `SLSKSOURCE_CACHE_TTL` | `2m` | How long a search result is reused (5s to 1h). |
| `SLSKSOURCE_SEARCH_BUDGET` | `24` | Searches sent to slskd per window, 1 to 200. Soulseek bans heavy searchers, so keep it low. |
| `SLSKSOURCE_SEARCH_WINDOW` | `220s` | The window of that budget (10s to 1h). |
| `SLSKSOURCE_ALT_START_AFTER` | `3s` | Ask the next peer as well when the first sent nothing this long (0.5s to 30s). |
| `SLSKSOURCE_ALT_PARALLEL` | `2` | Peers asked at once for one file, 1 to 5. The first to send bytes wins. |
| `SLSKSOURCE_PRESS_BUDGET` | `20s` | Total time one play may wait for its first byte (5s to 28s). |

`SLSKSOURCE_MODEL_SEEDS` only widens a test. Ignore it.

## Update

1. Get the new version of this repository and a new `slsksource` program file (or let the script build it).
2. Run `sudo ./scripts/setup.sh --binary PATH` again (without `--binary` if it builds). Your token and settings stay. The service restarts, which only interrupts plays in progress.
3. In Ether, press "Check for update" on the SlskSource plugin if the version changed.

Docker: `git pull`, then `docker compose up -d --build`; `docker compose pull` updates slskd.

To go back, keep the old program file and run the script again with `--binary` pointing at it.

## Uninstall

```sh
sudo ./scripts/setup.sh --uninstall
```

It removes the service, the program file, the env file, the saved settings and the service user. slskd and your downloaded music stay. Then remove the plugin in Ether. Docker: `docker compose down`. The `data` folder holds your downloads and stays until you delete it.

## Privacy

The service logs to the system journal (Docker: the container log). The log contains the search words you or your Music plugin send, the Soulseek usernames of the people you download from, file names, and the paths of requests. It never logs the slskd API key or the token. Anyone who can read your journal can read this. Soulseek itself shows other users your username and what you search for and download, as with any Soulseek client.

The env file holds the API key and the token, so the script makes it readable by root only (mode 600).

## Lawful use

Use SlskSource only for music you have the right to have. What you download is your responsibility, and so is what you share. Laws differ by country. SlskSource is unofficial and is not affiliated with Soulseek or slskd.

## For developers

- Build: `go build -o slsksource ./cmd/slsksource`. Tests: `go vet ./...` and `go test ./...` (the `internal/serve` tests model slow peers in real time and take several minutes).
- The manifest is `cmd/slsksource/manifest.json`, embedded in the binary. It declares the `stream_source` capability for music (Newznab category 3000) and the secret `slskdApiKey`.
- Routes: `GET /ether/search`, `GET /ether/files/{id}`, `GET /ether/open/{id}`, `GET /play/{id}/{n}`, `GET /ether/health`, `GET /manifest.json`. Calls under `/ether/` need the token when one is set (header `X-Ether-Plugin-Credential` or query `token`).
- Search: one query goes out as up to three Soulseek searches side by side. Releases are folders of one user, named "Artist - Album [FORMAT]". When a file is gone (every known peer sent nothing and no other copy exists), open answers HTTP 410 and Ether asks another source.

License: GPL-3.0-only.
