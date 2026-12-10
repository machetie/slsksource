# SlskSource

## What this is

SlskSource is a small program that runs next to Ether. When your Music plugin cannot find an album anywhere else, SlskSource looks for it on Soulseek (a peer-to-peer network where people share music) through slskd (a Soulseek client that runs in the background), and Ether plays it while it downloads.

This is an unofficial project. It is not affiliated with Soulseek or slskd.

### The reference setup

This README lets you rebuild the setup the author runs. It looks like this:

```text
Plex app  ->  Ether  ->  Music plugin  ->  SlskSource  ->  slskd  ->  VPN or SOCKS5 proxy  ->  Soulseek
                                          (plugin program)  (Soulseek client)
```

- Ether runs on one Linux machine. SlskSource and slskd run on a machine of your choice, usually the same one.
- The Music plugin asks SlskSource for albums that no other source has. SlskSource searches Soulseek through slskd and hands Ether a play link.
- slskd sends all its Soulseek traffic through a VPN or a SOCKS5 proxy, so peers do not see your home address. A firewall rule (a kill switch) stops it from ever going out without that.
- slskd listens on port 50300, shares its downloads folder, and deletes downloads after 30 days.

You can copy all of it, or only the parts you want. The next sections say how.

## What you need

- A Linux machine that will run slskd and SlskSource, with systemd (Debian, Ubuntu and similar) or Docker with the compose plugin.
- Ether, already running, with Plex set up. Use Ether 0.3.30 or newer: the package route (pairing) needs it. Ether must be able to reach the machine that runs SlskSource.
- A Soulseek account. It is free: slskd creates it the first time you log in with a new name and password.
- A Music plugin build that plays releases from source plugins like this one. The stock Music plugin 0.3.3 does not do this yet. The change is in the open pull request <https://github.com/braedonsaunders/ether-plugin-music/pull/9>. Until it is released, the person who gave you this plugin gives you the package too.
- A VPN or a SOCKS5 proxy is recommended, so peers on Soulseek do not see your home address. See "Hide your address (VPN or SOCKS5 proxy)".
- For the script routes: `curl`. For the systemd route also `unzip` (the script unpacks slskd) and, for the SOCKS5 kill switch, `nftables` (`nft`); on Debian and Ubuntu: `sudo apt install curl unzip nftables`. For SlskSource: either a ready-made `slsksource` program file or Go (the version named in `go.mod`) to build it.

Ports:

| Port | Who | Meaning |
| --- | --- | --- |
| 32400 | Ether | Ether's web and API port. |
| 7010 | SlskSource | Ether talks to this. Keep it on your own network. |
| 5030 | slskd | slskd's web page and API. Listens on this machine only. |
| 50300 TCP | slskd | Soulseek peers connect in here. Forward it on your router (or on the VPN) for best results. Not used behind a SOCKS5 proxy. |

slskd and SlskSource must run on the same machine, because SlskSource plays the file slskd is still writing.

## Quick start: `scripts/install.sh`

This is the easiest way. One command, run on the machine that will run slskd. It asks a few plain questions, then does the work.

```sh
git clone https://github.com/machetie/slsksource.git && cd slsksource
./scripts/install.sh
```

Or without a checkout. The script then fetches the repository into `~/slsksource` (use `--dir PATH` for another folder) and runs itself from there:

```sh
bash <(curl -fsSL https://raw.githubusercontent.com/machetie/slsksource/main/scripts/install.sh)
```

It asks, in this order. Every question shows a default in brackets.

1. Docker or systemd? The default is Docker when `docker compose version` works, else systemd (needs root; the script re-runs itself with sudo).
2. Where does Ether run? (a) On this machine, as a program or in Docker with host networking (Ether's default). (b) On this machine, in Docker in bridge mode (it asks Ether's container name, default `ether`, and finds its network). (c) On another machine (it asks this machine's LAN address).
3. Install from the package (pairing, recommended) or add by address? For pairing it asks Ether's address as SlskSource will see it, and the one-use code from Ether.
4. Your Soulseek name and password (the password is hidden). A new name makes a free account.
5. Hide your address? (1) VPN with gluetun (Docker only), (2) SOCKS5 proxy (host, port, user, password), (3) nothing. Choosing nothing prints a warning that peers see your address.
6. Share your downloads on Soulseek? Default yes. See "Sharing".
7. Keep downloads how long? Default 30 days.

Then it:

- Docker: writes `.env` and `data/slskd/slskd.yml` (and `vpn.env` for gluetun), creates the data folders, writes `COMPOSE_FILE` into `.env` so a plain `docker compose up -d` keeps working, starts everything and waits until it is healthy.
- systemd: installs slskd 0.26.2, writes its config and unit, adds the kill switch for a proxy, starts slskd, waits until it is logged in to Soulseek, and then runs `scripts/setup.sh` for SlskSource. If slskd already answers on `127.0.0.1:5030`, it keeps it and asks for its API key and folders instead. In that case it changes nothing in that slskd: `--hide socks5` sets no proxy and installs no kill switch. Add them by hand: see "systemd with a SOCKS5 proxy and a kill switch" below (the `deploy/` files).
- Ends with a "next steps in Ether" block: what to upload or paste, which local host to allow, and notes that fit your answers.

Options:

- `--non-interactive`: ask nothing. Give every answer by flag or environment variable. `./scripts/install.sh --help` lists them.
- `--dry-run`: print every file it would write and every command it would run, and change nothing. Secrets are never printed. Try this first.
- `--dir PATH`: where to put the repository when it is not run from a checkout.
- `--uninstall`: undo what the script added. It runs `scripts/setup.sh --uninstall`. On Docker it runs `docker compose down` and keeps `data/`.

Running it again is safe: it only updates what you answer.

The sections below explain each part, for when you want to do it by hand or something goes wrong.

## Pick your layout

Two things decide the addresses: where Ether runs, and how SlskSource runs.

| Ether runs as | SlskSource runs as | SlskSource address (the address in the plugin) | Play-link address (`SLSKSOURCE_PUBLIC_URL`) | Pairing address (Ether as SlskSource sees it) | Local host to allow in Ether |
| --- | --- | --- | --- | --- | --- |
| A program on this machine | systemd | `http://127.0.0.1:7010` | not needed (default) | `http://127.0.0.1:32400` | `127.0.0.1` |
| A program on this machine | Docker | `http://127.0.0.1:7010` | `http://127.0.0.1:7010` | `http://192.168.1.20:32400` (this machine's LAN address; inside the container `127.0.0.1` is the container) | `127.0.0.1` |
| Docker, host network | systemd | `http://127.0.0.1:7010` | not needed (default) | `http://127.0.0.1:32400` | `127.0.0.1` |
| Docker, host network | Docker | `http://127.0.0.1:7010` | `http://127.0.0.1:7010` | `http://192.168.1.20:32400` | `127.0.0.1` |
| Docker, bridge network | systemd | `http://192.168.1.20:7010` (this machine's LAN address; listen on `0.0.0.0` with a token) | `http://192.168.1.20:7010` | `http://192.168.1.20:32400` | `192.168.1.20` |
| Docker, bridge network | Docker | `http://slsksource:7010` | `http://slsksource:7010` | `http://ether:32400` | `slsksource` |
| Another machine | systemd | `http://192.168.1.20:7010` (SlskSource's machine; listen on `0.0.0.0` with a token) | `http://192.168.1.20:7010` | `http://192.168.1.30:32400` (Ether's machine) | `192.168.1.20` |
| Another machine | Docker | `http://192.168.1.20:7010` (set `SLSKSOURCE_BIND=0.0.0.0`) | `http://192.168.1.20:7010` | `http://192.168.1.30:32400` | `192.168.1.20` |

`192.168.1.20` and `192.168.1.30` are examples. Use your own addresses. `ether` is Ether's container name; yours may differ.

Notes:

- "Pairing address" matters only for the package route. "Local host to allow" is set in Ether on the plugin's permissions page ("On your network").
- Ether's own Docker example uses `network_mode: host`. Then Ether and SlskSource share the machine's `127.0.0.1`, and nothing special is needed. In bridge mode, Ether can reach SlskSource only by a shared Docker network name or by the machine's LAN address. See "Ether runs in Docker".
- When SlskSource listens on more than loopback, always set `SLSKSOURCE_TOKEN`.

## Install from the package

This is the recommended route. You need the package (a `.etherpkg` file) and this repository on the machine that runs slskd. `scripts/install.sh` does steps 3 to 5 for you after you upload the package.

1. Download `community.slsksource-<version>.etherpkg` from the latest release: <https://github.com/machetie/slsksource/releases/latest>. Install slskd and log it in to Soulseek first (see "Install slskd (script route)").
2. In Ether, open Plugins, choose Add, and upload the `.etherpkg`. Enable the plugin. Until its program is connected, Ether says "It runs as its own program, and that program is not connected". That is expected.
3. Open SlskSource in the plugin list and press Pair. Copy the one-use code it shows.
4. On the machine that runs slskd, from this repository (the program file next to it, or Go installed), run:

   ```sh
   sudo ./scripts/setup.sh --ether-url http://<ether>:<port> --pairing-code <code>
   ```

   Use the pairing address from the layout table. The script asks for the slskd address and API key as usual, installs and starts the service, and waits up to 30 seconds for "Paired with Ether". When Ether runs on another machine, add `--ether-host <address of this machine>`.
5. In Ether, open SlskSource > permissions ("On your network") and allow the local host from the layout table, so Ether may fetch play links.
6. Press Test on the SlskSource page. It should say Ready.

The code works once and expires. After pairing, the service keeps a saved credential in its state folder (`/var/lib/slsksource/credential`) and reconnects by itself after a restart; run the script again without `--pairing-code` and the saved pairing is kept. To pair again, press Pair in Ether and give the service the new code (`--pairing-code` for the script, `ETHER_PAIRING_CODE` for Docker): the service notices a code it has not used before and drops the old saved credential itself. A spent code left in the settings does no harm. `--uninstall` removes the saved credential.

Settings you save on the plugin page in Ether reach the service through this connection. No HTTPS is needed (clean-room tested on Ether 0.3.30). The env file only supplies them until you do.

## Install slskd (script route)

The script route needs slskd on the machine first. `scripts/install.sh` does this for you. By hand, with systemd:

1. Download slskd 0.26.2 for your machine from <https://github.com/slskd/slskd/releases/tag/0.26.2>: `slskd-0.26.2-linux-x64.zip`, or `slskd-0.26.2-linux-arm64.zip` on a 64-bit ARM machine. Unpack it into `/opt/slskd`.
2. Make the user and folders:

   ```sh
   sudo useradd --system --no-create-home --shell /usr/sbin/nologin slskd
   sudo install -d -o slskd -g slskd -m 750 /var/lib/slskd/data /var/lib/slskd/downloads /var/lib/slskd/incomplete
   sudo install -d -o root -g slskd -m 750 /etc/slskd
   ```

3. Copy `deploy/slskd.yml.example` to `/etc/slskd/slskd.yml`. Fill in the `CHANGE-ME` values: your Soulseek name and password, and an API key (`head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'`). Then:

   ```sh
   sudo chown root:slskd /etc/slskd/slskd.yml && sudo chmod 640 /etc/slskd/slskd.yml
   ```

4. Copy `deploy/slskd.service` to `/etc/systemd/system/`, then `sudo systemctl daemon-reload && sudo systemctl enable --now slskd`.
5. Check that it logged in: open `http://127.0.0.1:5030` on that machine, or run `journalctl -u slskd -n 30`.

Keep the API key. SlskSource needs it. See "slskd settings that matter" for what each value in the example file does.

## Install with the script (Linux with systemd)

Use this when slskd already runs, or after the section above. Do these steps in order.

1. Have slskd installed and logged in to Soulseek, with an API key. In slskd's configuration the key sits under `web.authentication.api_keys` in `slskd.yml` (or use the `SLSKD_API_KEY` setting).
2. Get this repository onto the machine (`git clone`, or unpack the download). Put the `slsksource` program file next to it, or have Go installed so the script can build one.
3. Run the script as root:

   ```sh
   sudo ./scripts/setup.sh
   ```

   It looks for slskd, asks for its address and API key (what you type for the key is hidden), asks where slskd keeps its downloads, makes a random token, installs and starts the service, and checks that it answers. Running it twice is safe: it keeps your token and settings.
4. The script ends by printing one address that looks like `http://127.0.0.1:7010/manifest.json?token=...`. You need it only for "Other way: add by address". The package route does not use it.

Useful script options: `--binary PATH` (use a ready program file), `--ether-host ADDRESS` (Ether runs on another machine), `--ether-url URL` and `--pairing-code CODE` (package route), `--non-interactive`, `--uninstall`. Run `./scripts/setup.sh --help` for all of them.

## Other way: add by address

Use this when you did not install the package.

1. In Ether, open Plugins and choose Add plugin.
2. Paste the address the script printed (it ends in `?token=` and a long string). Switch on "Allow local network address" in the Add plugin dialog: without it Ether 0.3.30 refuses an address on your own network and only says "Something went wrong". Confirm.
3. Open SlskSource in the plugin list and go to its permissions ("On your network"). Allow the local host from the layout table. In a clean test with Ether 0.3.30 the health check showed Ready without this, so it is not needed to add the plugin. It may still be needed for play links that point to this machine, so allow it when it applies. Skip this step if SlskSource listens on another address and you gave that address as the plugin address.
4. Press Test on the SlskSource page, or wait a minute for the health check. It should say Ready.
5. Make sure your Music plugin is a build that plays releases from source plugins (see "What you need").

The token in the address is a password. Anyone who has it can use your SlskSource. Do not post the address.

The token does not protect the play links (`/play/...`). They only serve files of releases the plugin has already listed, and the ids are not secret (they are derived from the Soulseek user and folder name), so anyone who can reach the port and knows a listed release can stream it. So do not expose port 7010 to the internet; keep it on your own network (the default only listens on this machine).

## Docker route

This starts slskd and SlskSource together. You need Docker with the compose plugin. The compose file pins slskd to the released version `0.26.2` (not `latest`); raise it on purpose when you want a newer slskd. `scripts/install.sh` does these steps for you.

1. Make the settings file. This writes `.env` with a random slskd API key, slskd web password and SlskSource token, and your user and group numbers. It never overwrites an existing `.env`, and it does not print the secrets:

   ```sh
   ./scripts/make-env.sh
   ```

2. Open `.env` in an editor and fill in your Soulseek name and password (`SOULSEEK_USERNAME`, `SOULSEEK_PASSWORD`). The other keys are explained in `.env.example` and in the settings reference below:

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

   To add a VPN, a proxy or Ether's network, add the extra compose files named in the sections below with `-f`, for example `docker compose -f docker-compose.yml -f docker-compose.vpn.yml up -d --build`. Or set `COMPOSE_FILE=docker-compose.yml:docker-compose.vpn.yml` in `.env`, and plain `docker compose up -d` uses them.
5. Check that both run: `docker compose ps`, then `curl http://127.0.0.1:7010/manifest.json`.
6. Connect it to Ether. Package route: install the package and press Pair in Ether, put `ETHER_URL_FOR_PAIRING` and `ETHER_PAIRING_CODE` in `.env` (Ether's address as the container sees it, see the layout table), run `docker compose up -d`, and allow the local host from the layout table. Add-by-address route: the address is `http://127.0.0.1:7010/manifest.json?token=YOUR-TOKEN` (the `SLSKSOURCE_TOKEN` value in `.env`); follow "Other way: add by address". If Ether runs on another machine, see the notes in `.env.example`.

By default `docker-compose.yml` lists no shared folders, so the Docker route shares nothing on Soulseek. See "Sharing".

slskd's file retention has no environment variable. To delete old downloads, put `retention.files.complete` and `retention.files.incomplete` (minutes) in `data/slskd/slskd.yml`, the same as in `deploy/slskd.yml.example`. `scripts/install.sh` writes this file for you.

## Ether runs in Docker

Ether's own Docker example uses `network_mode: host`. Then Ether sees the machine's own `127.0.0.1`, and SlskSource at `127.0.0.1:7010` works with no changes. Use the normal routes above. For the package route from the Docker route, give the pairing address as the machine's LAN address (for example `http://192.168.1.20:32400`), because inside the SlskSource container `127.0.0.1` is the container itself.

Ether in bridge mode (Docker Desktop, or when Plex already uses port 32400 on the host) cannot reach `127.0.0.1` on the host. Put SlskSource on Ether's Docker network:

1. Find Ether's network: `docker inspect ether --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}'` (replace `ether` with your Ether container's name).
2. In `.env`, set:

   ```text
   ETHER_DOCKER_NETWORK=<the network name>
   SLSKSOURCE_PUBLIC_URL=http://slsksource:7010
   ETHER_URL_FOR_PAIRING=http://ether:32400
   ```

   `ETHER_URL_FOR_PAIRING` is only for the package route. Use Ether's container name and port.
3. Start with the extra file: `docker compose -f docker-compose.yml -f docker-compose.ether-network.yml up -d --build`. SlskSource is now reachable from Ether as `http://slsksource:7010`.
4. In Ether, allow the local host `slsksource` (permissions, "On your network"). A name and port such as `slsksource:7010` is also accepted. For the add-by-address route, paste `http://slsksource:7010/manifest.json?token=YOUR-TOKEN`.
5. If you use Ether's outbound proxy (Settings > Outbound internet), add `slsksource` to its Bypass list. See below.

When Ether runs in bridge mode and SlskSource runs with systemd, use the machine's LAN address instead: listen on `0.0.0.0`, set a token, and use `http://192.168.1.20:7010` as the public URL.

## Hide your address (VPN or SOCKS5 proxy)

Why: on Soulseek, every peer you search or download from sees your IP address. A VPN or proxy shows them the provider's address instead. slskd connects out for everything it does, so route all of its traffic through the VPN or proxy and make sure it cannot go out any other way.

A VPN encrypts the traffic and can forward an incoming port. A SOCKS5 proxy only hides your address: it does not encrypt, and peers cannot connect in through it, so port 50300 does not work. Searching and downloading still work. Many VPN providers include a SOCKS5 proxy. Use a VPN when you can.

### Docker with gluetun (a VPN with a kill switch)

gluetun is a VPN client in a container. slskd runs inside gluetun's network, and gluetun's firewall blocks all slskd traffic while the VPN is down.

1. Copy `vpn.env.example` to `vpn.env` and fill in your provider's settings. `vpn.env.example` has an OpenVPN example and a WireGuard example, and links to gluetun's list of providers. Keep the file private: `chmod 600 vpn.env`.
2. The host needs `/dev/net/tun`.
3. Start: `docker compose -f docker-compose.yml -f docker-compose.vpn.yml up -d --build`. SlskSource talks to slskd at `http://gluetun:5030`.
4. The slskd web page is still on `127.0.0.1:5030`; it is published by gluetun. If your provider forwards a port to you, see the last lines of `vpn.env.example` (`FIREWALL_VPN_INPUT_PORTS`).
5. Check: `docker compose exec gluetun wget -qO- https://ifconfig.me` should print the provider's address, not yours (gluetun logs its public IP when it connects, too).

### Docker with a SOCKS5 proxy

1. Put the proxy in `.env`: `SOCKS5_HOST`, `SOCKS5_PORT` (default 1080), `SOCKS5_USERNAME`, `SOCKS5_PASSWORD`.
2. Start: `docker compose -f docker-compose.yml -f docker-compose.socks5.yml up -d --build`.

This file publishes only the web page on `127.0.0.1:5030` (no incoming port). Docker has no kill switch here: if the proxy setting is wrong, slskd will not connect, but nothing stops it going out directly if you remove the setting. Prefer gluetun when your provider offers a VPN.

### systemd with a SOCKS5 proxy and a kill switch

`install.sh --hide socks5` does these steps only when it installs slskd itself. With a slskd that already runs, do them by hand as below.

1. Fill in the `soulseek.connection.proxy` block in `/etc/slskd/slskd.yml` (see `deploy/slskd.yml.example`): `enabled: true`, the proxy's address and port, and its login.
2. Copy `deploy/slskd-killswitch.nft.example` to `/etc/slskd/killswitch.nft` and edit it. It allows slskd to reach only this machine, your DNS server and the proxy. Fill in:
   - `SLSKD_UID` (the number in `meta skuid`): `id -u slskd`.
   - `DNS_IP` (two lines): the server in `grep nameserver /etc/resolv.conf`.
   - `PROXY_NETS` (the `elements` line): the proxy's addresses from `getent ahostsv4 YOUR-PROXY-HOST`. Write `/24` networks around them, because a proxy name often points at several servers that change.
   - `PROXY_PORT` (the `dport 1080` line): the proxy's port.
3. Copy `deploy/slskd-killswitch.service` to `/etc/systemd/system/` and run `sudo systemctl enable --now slskd-killswitch`. In `/etc/systemd/system/slskd.service` uncomment the two `slskd-killswitch` lines so slskd never starts without the rule, then `sudo systemctl daemon-reload && sudo systemctl restart slskd`.
4. Verify the kill switch. This must fail (time out), because the slskd user may not reach the internet directly:

   ```sh
   sudo -u slskd curl -m5 https://example.com
   ```

   Also check that slskd is logged in: `journalctl -u slskd -n 30`.

A proxy name often resolves to several addresses, and slskd keeps retrying the first one even when it is down. `scripts/install.sh` installs a small helper, `deploy/slskd-proxy-pick.sh`, as `/usr/local/sbin/slskd-proxy-pick`, run before slskd starts. It tries each address with a TCP connection and pins one that answers in `/etc/hosts` (on a line ending `# slskd-proxy-pick`). Run it with `--repick` to choose again.

### Already using a proxy or gluetun for Ether?

Ether has its own outbound proxy (Settings > Outbound internet: an http, https or socks5 address, with presets `http://gluetun:8888` and `socks5://gluetun:1080`). It carries only Ether's own web requests (indexers, add-ons, plugins, Live TV, debrid, Usenet). It never carries Soulseek traffic, because that is slskd's own connection, and plugins cannot use it. So slskd needs its own setting.

- Use the same provider for slskd. Give slskd the provider's SOCKS5 proxy, or its own gluetun.
- A gluetun can offer a SOCKS5 server (`SOCKS5_ENABLED=on`, port 1080). That exists only in recent gluetun images (`qmcgaw/gluetun:latest`), not in v3.41. Its HTTP proxy (port 8888) does not work for slskd, which needs SOCKS5. You can point slskd at `gluetun:1080` when slskd's container is on the same Docker network as that gluetun. This is not automated: set it up by hand.
- Or join gluetun's network, as `docker-compose.vpn.yml` does with its own gluetun.
- If Ether's outbound proxy is on and Ether reaches SlskSource by a Docker name such as `slsksource`, Ether sends that request to the proxy and it fails. Add `slsksource` to the Bypass list in Ether's outbound settings. Loopback and plain private addresses (for example `192.168.1.20`) are bypassed already.

## slskd settings that matter

The reference values are in `deploy/slskd.yml.example`. The Docker route sets the same things with `SLSKD_*` variables in `docker-compose.yml`.

| Setting | Reference value | Why |
| --- | --- | --- |
| `web.ip_address` | `127.0.0.1` | The slskd web page and API answer on this machine only. |
| `web.https.disabled` | `true` | Plain HTTP on loopback is enough; nothing leaves the machine. |
| `web.authentication.api_keys.slsksource` | a random key, `role: administrator`, `cidr: 127.0.0.1/32` | SlskSource's key. The `cidr` stops anyone else on your network using it. |
| `soulseek.username`, `soulseek.password` | yours | A new name creates a free account. |
| `soulseek.listen_port` | `50300` | The port peers connect to. Forward it on your router or VPN. Useless behind a SOCKS5 proxy. |
| `soulseek.connection.proxy` | `enabled: false` | Switch on and fill in for a SOCKS5 proxy. |
| `directories.downloads` | `/var/lib/slskd/downloads` | Finished downloads. SlskSource reads this folder (`SLSKSOURCE_DOWNLOADS_DIR`). |
| `directories.incomplete` | `/var/lib/slskd/incomplete` | Unfinished downloads. SlskSource plays from here while a file is still arriving (`SLSKSOURCE_INCOMPLETE_DIR`). |
| `shares.directories` | the downloads folder | What others may fetch from you. Remove it to share nothing. See "Sharing". |
| `retention.files.complete` | `43200` (minutes, 30 days) | Deletes finished downloads so the disk does not fill. Docker has no variable for this: use `slskd.yml`. |
| `retention.files.incomplete` | `1440` (minutes, 1 day) | Deletes abandoned partial files. |
| `remote_configuration` | `false` | Nobody can change slskd's config through its API. |

## Is it working?

- The service answers: `curl http://127.0.0.1:7010/manifest.json` prints some JSON.
- The health check: `curl -H "X-Ether-Plugin-Credential: YOUR-TOKEN" http://127.0.0.1:7010/ether/health` prints `"status":"ok"` when slskd is logged in to Soulseek and both folders can be read. The same check shows in Ether as Ready.
- A search without Ether: `curl -H "X-Ether-Plugin-Credential: YOUR-TOKEN" "http://127.0.0.1:7010/ether/search?query=ARTIST%20ALBUM&category=3000"` prints the releases it found.
- Add-by-address route only: Ether's log may warn `plugin configuration requires TLS` when it tries to deliver settings. That is harmless: SlskSource reads its settings from its env file. In the package route settings arrive through the pairing connection.
- The log: `journalctl -u slsksource -n 30` (Docker: `docker compose logs slsksource`). A search shows a line `search "..."`.
- A real test: in the Music plugin, search for an album that your other sources do not have. A first search can take 5 to 6 seconds.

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
| Health says "slskd is not logged in to Soulseek" and slskd runs behind a VPN or proxy | The VPN is down, or the proxy address, port or login is wrong, or the proxy cannot reach Soulseek | Look at `journalctl -u slskd -n 50` (Docker: `docker compose logs slskd gluetun`). Check the proxy values. For a proxy name with several addresses, run `slskd-proxy-pick --repick`. Test the proxy from another tool first. |
| slskd cannot connect at all after you set up the kill switch | The kill switch lists the wrong DNS server, proxy networks or port, or the wrong uid | Run `sudo nft list table inet slskd_killswitch` and compare with `grep nameserver /etc/resolv.conf`, `getent ahostsv4 YOUR-PROXY-HOST` and `id -u slskd`. To test without it, `sudo systemctl stop slskd-killswitch` (slskd is then not protected until you start it again). |
| Health says a folder "cannot be read" | Wrong folder path, or the service user cannot open it | Use the full path of slskd's downloads and incomplete folders. Give the service user the group that owns them, then run the script again. |
| Ether says the plugin is blocked or the play link fails | The grant for the local host is missing, or the address is wrong | Allow the local host from the layout table in the plugin's permissions. When Ether runs on another machine or in Docker, set `SLSKSOURCE_PUBLIC_URL`. |
| Ether runs in Docker (bridge mode) and cannot reach SlskSource at `127.0.0.1` | In bridge mode `127.0.0.1` is Ether's own container | Put SlskSource on Ether's network (`docker-compose.ether-network.yml`, see "Ether runs in Docker") or use the machine's LAN address. |
| Ether's outbound proxy is on and SlskSource is unreachable or the play link fails | Ether sends the Docker name (for example `slsksource`) to its proxy | Add `slsksource` to the Bypass list in Ether's outbound internet settings. |
| Ether says "unauthorized" (HTTP 401) | The token in the address is missing or wrong | Add the plugin again with the exact address the script printed. |
| Searches find nothing | A rare album, or the search budget is used up, or slskd is not logged in | Try a more common album. Wait a few minutes. Check the health line above. |
| The first play is slow | A search takes about 5 to 6 seconds, and a slow peer takes up to 20 seconds to start sending | Wait. SlskSource asks a second peer when the first stays silent. Slow starts are normal on Soulseek. |
| The script says settings from a saved file win | `settings.json` in the state folder holds old settings | Delete `/var/lib/slsksource/settings.json` and restart the service. |
| You changed `SLSKSOURCE_SLSKD_API_KEY`, `SLSKSOURCE_SLSKD_URL` or `SLSKSOURCE_DOWNLOADS_DIR` (or the docker `.env`) and Health still shows the old values | Once settings were saved through Ether (`/ether/configure`), the saved `settings.json` in the state folder wins over environment variables, which are read only when no valid file exists | Delete `/var/lib/slsksource/settings.json` (or `settings.json` in `SLSKSOURCE_STATE_DIR`) and restart the service, then set the options again in Ether. |

## Sharing

slskd is a Soulseek client. On Soulseek people share folders with each other. slskd shares only the folders listed under `shares` in its own configuration (the slskd documentation says the list is empty by default). SlskSource never changes that list.

- The reference setup (`deploy/slskd.yml.example`) shares the downloads folder, so other people can fetch what you downloaded.
- The Docker route shares nothing unless you add `SLSKD_SHARED_DIR` to `docker-compose.yml`, or `shares` to `data/slskd/slskd.yml`.
- To share nothing extra, keep the downloads and incomplete folders off the list.

Be aware that some Soulseek users do not send files to people who share nothing, so a few downloads may be slower. The choice is yours, in slskd.

## Why settings come from the env file (add-by-address route)

This applies only to the add-by-address route. In the package (pairing) route, settings you save in Ether reach the service through the pairing connection, with no HTTPS needed.

Ether only sends a plugin its settings over HTTPS (a secure address). The add-by-address route uses plain HTTP on your own network, so the settings are read from the env file instead, and the Ether settings page for SlskSource cannot change them. To change a setting, edit the env file (or run the script again) and restart the service. If you do set up HTTPS (`SLSKSOURCE_TLS_CERT` and `SLSKSOURCE_TLS_KEY`), Ether saves the settings you type in its plugin page, and those saved settings win over the env file.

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
| `ETHER_PAIRING_CODE` | none | The one-use code from Ether > Plugins > SlskSource > Pair. After a successful pairing the credential is saved in the state folder and the code is not needed again. A code different from the last one that paired replaces the saved credential (the service keeps a hash of the last code in `pairing-code.sha256` in the state folder to tell). |
| `SLSKSOURCE_STATE_DIR` | `/var/lib/slsksource` | Where `settings.json` and `releases.json` (the list of found releases) live. |
| `SLSKSOURCE_TLS_CERT` | none | TLS certificate file. With the key, the service speaks HTTPS and Ether can deliver settings. |
| `SLSKSOURCE_TLS_KEY` | none | TLS key file. |

`SLSKSOURCE_MODEL_SEEDS` only widens a test. Ignore it.

Docker `.env` keys (see `.env.example`). They feed `docker-compose.yml` and the add-on files:

| Key | Default | Meaning |
| --- | --- | --- |
| `SOULSEEK_USERNAME`, `SOULSEEK_PASSWORD` | none (required) | Your Soulseek account. |
| `SLSKD_API_KEY` | made by `make-env.sh` | The key SlskSource uses to talk to slskd. |
| `SLSKD_WEB_USERNAME`, `SLSKD_WEB_PASSWORD` | `slskd`, made by `make-env.sh` | Login for slskd's own web page. |
| `SLSKSOURCE_TOKEN` | made by `make-env.sh` | The password Ether must send to SlskSource. |
| `SLSK_UID`, `SLSK_GID` | `1000` | The user and group the containers run as. `make-env.sh` sets your own. |
| `SLSKSOURCE_BIND` | `127.0.0.1` | Host address SlskSource's port is published on. Use `0.0.0.0` when Ether is on another machine. |
| `SLSKSOURCE_PUBLIC_URL` | `http://127.0.0.1:7010` | As in the table above. |
| `ETHER_URL_FOR_PAIRING` | empty | Ether's address as the SlskSource container sees it (package route). Becomes `SLSKSOURCE_ETHER_URL`. |
| `ETHER_PAIRING_CODE` | empty | The one-use pairing code (package route). |
| `ETHER_DOCKER_NETWORK` | empty | Name of Ether's Docker network. Needed by `docker-compose.ether-network.yml` only. |
| `SOCKS5_HOST`, `SOCKS5_PORT`, `SOCKS5_USERNAME`, `SOCKS5_PASSWORD` | empty, `1080`, empty, empty | The SOCKS5 proxy for slskd. Used by `docker-compose.socks5.yml` only. |

## Update

1. Get the new version of this repository and a new `slsksource` program file (or let the script build it).
2. Run `sudo ./scripts/setup.sh --binary PATH` again (without `--binary` if it builds). Your token and settings stay. The service restarts, which only interrupts plays in progress.
3. In Ether, press "Check for update" on the SlskSource plugin if the version changed.

Docker: `git pull`, then `docker compose up -d --build`; `docker compose pull` updates slskd.

To go back, keep the old program file and run the script again with `--binary` pointing at it.

## Uninstall

Easiest: `./scripts/install.sh --uninstall` (if you used it). Otherwise:

```sh
sudo ./scripts/setup.sh --uninstall
```

It removes the service, the program file, the env file, the saved settings and the service user. slskd and your downloaded music stay. Then remove the plugin in Ether. Docker: `docker compose down`. The `data` folder holds your downloads and stays until you delete it.

## Privacy

The service logs to the system journal (Docker: the container log). The log contains the search words you or your Music plugin send, the Soulseek usernames of the people you download from, file names, and the paths of requests. It never logs the slskd API key or the token. Anyone who can read your journal can read this. Soulseek itself shows other users your username and what you search for and download, as with any Soulseek client. A VPN or proxy hides your address, not your username.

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
