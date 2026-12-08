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
- For the script route: `curl`, and either a ready-made `slsksource` program file or Go (the version named in `go.mod`) to build it. For the Docker route: Docker with the compose plugin.

slskd and SlskSource must run on the same machine, because SlskSource plays the file slskd is still writing.

## Install from the package

This is the easiest route for friends. You need the package (a `.etherpkg` file) and this repository on the machine that runs slskd.

1. Download `community.slsksource-<version>.etherpkg` from the latest release: <https://github.com/machetie/slsksource/releases/latest>. Install slskd and log it in to Soulseek first (see the script route below, steps 1 and 2).
2. In Ether, open Plugins, choose Add, and upload the `.etherpkg`. Enable the plugin. Until its program is connected, Ether says "It runs as its own program, and that program is not connected". That is expected.
3. Open SlskSource in the plugin list and press Pair. Copy the one-use code it shows.
4. On the machine that runs slskd, from this repository (the program file next to it, or Go installed), run:

   ```sh
   sudo ./scripts/setup.sh --ether-url http://<ether>:<port> --pairing-code <code>
   ```

   It asks for the slskd address and API key as usual, installs and starts the service, and waits up to 30 seconds for "Paired with Ether". When Ether runs on another machine, add `--ether-host <address of this machine>`.
5. In Ether, open SlskSource > permissions ("On your network") and allow the local host `127.0.0.1` (when Ether runs on another machine: the address you gave with `--ether-host`), so Ether may fetch play links.
6. Press Test on the SlskSource page. It should say Ready.

The code works once and expires. After pairing, the service keeps a saved credential in its state folder (`/var/lib/slsksource/credential`) and reconnects by itself after a restart; run the script again without `--pairing-code` and the saved pairing is kept. To pair again, press Pair in Ether and run the script with the new code. `--uninstall` removes the saved credential.

Settings you save on the plugin page in Ether reach the service through this connection (no HTTPS needed); the env file still supplies them until you do.

## Install with the script (Linux with systemd)

This is the main route. Do these steps in order.

1. Install slskd and log it in to Soulseek. The slskd project documents how: <https://github.com/slskd/slskd>. Its documented routes are Docker and a downloaded program file. This repository does not install slskd for you. (If you prefer Docker for everything, use the Docker route further down instead.)
2. In slskd's web page, make an API key, or set one in its configuration (`web.authentication.api_keys` in `slskd.yml`, or the `SLSKD_API_KEY` setting). Keep it for step 4.
3. Get this repository onto the machine (`git clone`, or unpack the download). Put the `slsksource` program file next to it, or have Go installed so the script can build one.
4. Run the script as root:

   ```sh
   sudo ./scripts/setup.sh
   ```

   It looks for slskd, asks for its address and API key (what you type for the key is hidden), asks where slskd keeps its downloads, makes a random token, installs and starts the service, and checks that it answers. Running it twice is safe: it keeps your token and settings.
5. The script ends by printing one address that looks like `http://127.0.0.1:7010/manifest.json?token=...`. Paste it into Ether (next section).

Useful script options: `--binary PATH` (use a ready program file), `--ether-host ADDRESS` (Ether runs on another machine), `--non-interactive`, `--uninstall`. Run `./scripts/setup.sh --help` for all of them.

## Other way: add by address

Use this when you did not install the package. 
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

## Docker route

This starts slskd and SlskSource together. You need Docker with the compose plugin. The compose file pins slskd to the released version `0.26.2` (not `latest`); raise it on purpose when you want a newer slskd.

1. Make the settings file. This writes `.env` with a random slskd API key, slskd web password and SlskSource token, and your user and group numbers. It never overwrites an existing `.env`, and it does not print the secrets:

   ```sh
   ./scripts/make-env.sh
   ```

2. Open `.env` in an editor and fill in your Soulseek name and password (`SOULSEEK_USERNAME`, `SOULSEEK_PASSWORD`):

   ```sh
   nano .env
   ```

3. Make the folders the containers share, as your own user:

   ```sh
   mkdir -p data/slskd data/downloads data/incomplete data/slsksource
   ```

4. Start both:

   ```sh
   docker compose up -d --build
   ```

5. Check that both run: `docker compose ps`, then `curl http://127.0.0.1:7010/manifest.json`.
6. The address for Ether is `http://127.0.0.1:7010/manifest.json?token=YOUR-TOKEN` (the `SLSKSOURCE_TOKEN` value in `.env`). Then follow "Add it to Ether" above. If Ether runs on another machine, see the notes in `.env.example`.

The Docker route shares nothing on Soulseek: `docker-compose.yml` lists no shared folders.

## Something is wrong

| What you see | Likely cause | What to do |
| --- | --- | --- |
| Ether says "It runs as its own program, and that program is not connected" (waiting for its program) | The service is not running, or it has not been paired | Check `systemctl status slsksource` and `journalctl -u slsksource -n 30`. If it says "waiting for a pairing code", press Pair in Ether and run `setup.sh --ether-url ... --pairing-code ...` again. |
| The script or the log says Ether refused the pairing code | Codes work once and expire | Press Pair in Ether again and run the script with the new code. |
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
| You changed `SLSKSOURCE_SLSKD_API_KEY`, `SLSKSOURCE_SLSKD_URL` or `SLSKSOURCE_DOWNLOADS_DIR` (or the docker `.env`) and Health still shows the old values | Once settings were saved through Ether (`/ether/configure`), the saved `settings.json` in the state folder wins over environment variables, which are read only when no valid file exists | Delete `/var/lib/slsksource/settings.json` (or `settings.json` in `SLSKSOURCE_STATE_DIR`) and restart the service, then set the options again in Ether. |

## Sharing

slskd is a Soulseek client. On Soulseek people share folders with each other. slskd shares only the folders listed under `shares` in its own configuration (the slskd documentation says the list is empty by default). SlskSource never changes that list. If your downloads folder is on it, other people can fetch what you downloaded. To share nothing extra, keep the downloads and incomplete folders off the list. Be aware that some Soulseek users do not send files to people who share nothing, so a few downloads may be slower. The choice is yours, in slskd.

## Why settings come from the env file

Ether only sends a plugin its settings over HTTPS (a secure address). This setup uses plain HTTP on your own machine, so the settings are read from the env file instead, and the Ether settings page for SlskSource cannot change them. To change a setting, edit the env file (or run the script again) and restart the service. If you do set up HTTPS (`SLSKSOURCE_TLS_CERT` and `SLSKSOURCE_TLS_KEY`), Ether saves the settings you type in its plugin page, and those saved settings win over the env file.

## Settings reference

The script and the Docker route write these for you. Set them in the env file (`/etc/slsksource/slsksource.env`; Docker: `docker-compose.yml` and `.env`). The service reads them when it starts. A value that is not understood or out of range is logged and the default is used.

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
| `SLSKSOURCE_ETHER_URL` (or `ETHER_URL`) | none | Address of Ether, for the package route: the service dials Ether and pairs with the one-use code in `ETHER_PAIRING_CODE`. With it, a wildcard `SLSKSOURCE_LISTEN` needs `SLSKSOURCE_PUBLIC_URL`. |
| `ETHER_PAIRING_CODE` | none | The one-use code from Ether > Plugins > SlskSource > Pair. After a successful pairing the credential is saved in the state folder and the code is not needed again. |
| `SLSKSOURCE_STATE_DIR` | `/var/lib/slsksource` | Where `settings.json` and `releases.json` (the list of found releases) live. |
| `SLSKSOURCE_TLS_CERT` | none | TLS certificate file. With the key, the service speaks HTTPS and Ether can deliver settings. |
| `SLSKSOURCE_TLS_KEY` | none | TLS key file. |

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

## Install by hand (advanced)

Use this only if you do not want to use the script or Docker.

1. Build the program: `go build -o slsksource ./cmd/slsksource`.
2. Create a user and the folders, and install the program:

   ```sh
   sudo useradd --system --no-create-home --shell /usr/sbin/nologin slsksource
   sudo install -d -o slsksource -g slsksource -m 700 /var/lib/slsksource
   sudo install -d -m 755 /etc/slsksource
   sudo install -m 755 slsksource /usr/local/bin/slsksource
   ```

3. Make the settings file `/etc/slsksource/slsksource.env` (mode 600, see `deploy/slsksource.env.example` and the settings table above). It needs at least `SLSKSOURCE_TOKEN`, `SLSKSOURCE_SLSKD_URL`, `SLSKSOURCE_SLSKD_API_KEY`, `SLSKSOURCE_DOWNLOADS_DIR` and `SLSKSOURCE_INCOMPLETE_DIR`.
4. Let the service user read slskd's download folders (add it to the group that owns them: `sudo usermod -aG GROUP slsksource`).
5. Copy `deploy/slsksource.service` to `/etc/systemd/system/`, change its `SupplementaryGroups=` line to that group (or delete the line), then `sudo systemctl enable --now slsksource`.

The unit file, as it is in `deploy/slsksource.service`:

```ini
[Unit]
Description=SlskSource (Ether last-resort Soulseek music source plugin)
After=network-online.target slskd.service
Wants=network-online.target

[Service]
Type=simple
User=slsksource
Group=slsksource
SupplementaryGroups=slskd
EnvironmentFile=/etc/slsksource/slsksource.env
ExecStart=/usr/local/bin/slsksource
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/slsksource
ReadOnlyPaths=/etc/slsksource
MemoryMax=200M

[Install]
WantedBy=multi-user.target
```

## For developers

Build and test commands, the manifest and the routes are in [docs/development.md](docs/development.md).

License: GPL-3.0-only.
