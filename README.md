# SlskSource

SlskSource is a small program that runs next to Ether. When your Music plugin cannot find an album anywhere else, SlskSource looks for it on Soulseek (a peer-to-peer network where people share music) through slskd (a Soulseek client that runs in the background), and Ether plays it while it downloads.

slskd and SlskSource run on one Linux machine. slskd sends its Soulseek traffic through a VPN or a SOCKS5 proxy, so peers do not see your home address. This is an unofficial project, not affiliated with Soulseek or slskd.

## What you need

- [ ] Ether, already running with Plex set up, version 0.3.30 or newer (the package route needs it). Ether must be able to reach the machine that runs SlskSource.
- [ ] A Music plugin build that plays releases from source plugins. The stock Music plugin 0.3.3 does not do this yet. The change is in the open pull request <https://github.com/braedonsaunders/ether-plugin-music/pull/9>. Until it is released, the person who gave you this plugin gives you the package too.
- [ ] A Linux machine with Docker (and the compose plugin) or systemd (Debian, Ubuntu and similar), for slskd and SlskSource. They must run on the same machine, because SlskSource plays the file slskd is still writing.
- [ ] A Soulseek account. It is free: slskd creates it the first time you log in with a new name and password.
- [ ] Recommended: a VPN or a SOCKS5 proxy (see "Hide your address").

| Port | Who | Meaning |
| --- | --- | --- |
| 32400 | Ether | Ether's web and API port. |
| 7010 | SlskSource | Ether talks to this. Keep it on your own network. |
| 5030 | slskd | slskd's web page and API. This machine only. |
| 50300 TCP | slskd | Soulseek peers connect in here. Forward it on your router or VPN for best results. Not used behind a SOCKS5 proxy. |

## Quick start

One command, run on the machine that will run slskd. It asks a few plain questions (each shows a default in brackets), then does the work.

```sh
git clone https://github.com/machetie/slsksource.git && cd slsksource
./scripts/install.sh
```

Or without a checkout (the script fetches the repository into `~/slsksource`; `--dir PATH` picks another folder):

```sh
bash <(curl -fsSL https://raw.githubusercontent.com/machetie/slsksource/main/scripts/install.sh)
```

Prerequisites: `git` and `curl`; for the systemd route also `unzip` and (SOCKS5 kill switch) `nftables`: `sudo apt install git curl unzip nftables`. A minimal Debian has no `sudo`: run the commands as root, or `apt install sudo` first. SlskSource itself needs a ready `slsksource` program file or Go (the version in `go.mod`, newer than the Go in Debian's packages). The easy way is the ready program file on the release page, <https://github.com/machetie/slsksource/releases/latest>: download `slsksource-<version>-linux-<arch>` (amd64 or arm64) and the `sha256sums` file, check it with `sha256sum -c --ignore-missing sha256sums`, then pass it with `--binary PATH`. The Docker route builds inside Docker and needs none of this.

It asks, in this order:

1. Docker or systemd (default: Docker when `docker compose version` works; systemd needs root, the script re-runs itself with sudo).
2. Where Ether runs: on this machine (program, or Docker with host networking), in Docker bridge mode on this machine (it finds Ether's network), or on another machine (it asks this machine's LAN address).
3. Package (pairing, recommended) or add by address; for pairing, Ether's address and the one-use code.
4. Your Soulseek name and password. A new name makes a free account.
5. Hide your address: VPN with gluetun (Docker only), SOCKS5 proxy, or nothing (prints a warning that peers see your address).
6. Share your downloads on Soulseek (default yes) and how long to keep downloads (default 30 days).

At the end it prints the exact "next steps in Ether". Useful flags: `--dry-run` (print every file and command, change nothing; try this first) and `--uninstall`. All flags: `./scripts/install.sh --help`. Running it again is safe: it only updates what you answer. If slskd already answers on `127.0.0.1:5030`, the systemd route keeps it and asks for its API key and folders instead, and changes nothing in it (`--hide socks5` then sets no proxy and no kill switch: see [docs/manual-install.md](docs/manual-install.md#systemd-with-a-socks5-proxy-and-a-kill-switch)).

## Connect to Ether

The SlskSource service (Ether calls it the plugin's "sidecar") must run in both routes below; it does the searching and serves the play links. Connecting the sidecar, the pairing step, is needed only in the package route. When you add the plugin by address, Ether calls the service directly and never asks to connect a sidecar.

### Package and pairing (recommended)

1. Download `community.slsksource-<version>.etherpkg` from the latest release: <https://github.com/machetie/slsksource/releases/latest>.
2. In Ether, open Plugins, choose Add, upload the `.etherpkg` and enable the plugin. Until its program is connected, Ether says "It runs as its own program, and that program is not connected". That is expected.
3. Open SlskSource in the plugin list, press Pair, and give the installer the one-use code it shows (the installer asks). It waits up to 30 seconds for "Paired with Ether". Without the installer, on the machine that runs slskd:

   ```sh
   sudo ./scripts/setup.sh --ether-url http://<ether>:<port> --pairing-code <code>
   ```

   (Use the pairing address from [the layout table](docs/reference.md#pick-your-layout); for Ether on another machine add `--ether-host <address of this machine>`. More: [docs/manual-install.md](docs/manual-install.md).)
4. In SlskSource > permissions ("On your network"), allow the local host the installer printed, so Ether may fetch play links.
5. Press Test on the SlskSource page. It should say Ready.

The code works once and expires. After pairing, the service keeps a saved credential in its state folder (`/var/lib/slsksource/credential`) and reconnects by itself after a restart. To pair again, press Pair in Ether and give the service the new code (`--pairing-code` for the script, `ETHER_PAIRING_CODE` for Docker): a new code replaces the saved pairing. A spent code left in the settings does no harm. `--uninstall` removes the saved credential. Settings you save on the plugin page reach the service through this connection, and no HTTPS is needed (tested on Ether 0.3.30).

### Add by address (alternative)

Plugins > Add plugin, paste the address the installer printed (it ends in `?token=` and a long string), switch on "Allow local network address" (without it Ether 0.3.30 refuses an address on your own network and only says "Something went wrong"), confirm, then press Test.

- The token in the address is a password. Do not post the address.
- Play links (`/play/...`) are not protected by the token: they serve files of releases the plugin has listed, and the ids are not secret, so anyone who can reach the port and knows a listed release can stream it.
- So do not expose port 7010 to the internet; keep it on your own network (the default only listens on this machine).

Allowing the local host in permissions is not needed to add the plugin (Ether 0.3.30 showed Ready without it), but may be needed for play links to this machine. Skip it if SlskSource listens on another address and you gave that as the plugin address.

## Is it working?
- `curl http://127.0.0.1:7010/manifest.json` prints some JSON.
- `curl -H "X-Ether-Plugin-Credential: YOUR-TOKEN" http://127.0.0.1:7010/ether/health` prints `"status":"ok"` when slskd is logged in and both folders can be read (Ether shows this as Ready).
- A search without Ether: `curl -H "X-Ether-Plugin-Credential: YOUR-TOKEN" "http://127.0.0.1:7010/ether/search?query=ARTIST%20ALBUM&category=3000"`.
- The log: `journalctl -u slsksource -n 30` (Docker: `docker compose logs slsksource`). A search shows a line `search "..."`.
- A real test: in the Music plugin, search for an album your other sources do not have. A first search can take 5 to 6 seconds.
- Add-by-address only: Ether's log may warn `plugin configuration requires TLS`. That is harmless: settings come from the env file ([why](docs/reference.md#why-settings-come-from-the-env-file-add-by-address-route)).

## Something is wrong

| What you see | Likely cause | What to do |
| --- | --- | --- |
| Ether says "It runs as its own program, and that program is not connected", or that it is waiting for the sidecar | The service is not running, or it has not been paired (package route only) | Check `systemctl status slsksource` and `journalctl -u slsksource -n 30`. If it says "waiting for a pairing code", press Pair in Ether and give the service the new code. |
| The script or the log says Ether refused the pairing code | Codes work once and expire | Press Pair in Ether again and use the new code. |
| Ether says "Something went wrong" when you add the address | "Allow local network address" is off in the Add plugin dialog | Turn it on and add the plugin again. |
| After `--uninstall` Ether shows the plugin as an error (`remote: plugin request failed`) | The service is gone, the plugin is still listed | Remove the plugin in Ether. |
| The script says slskd "refused the API key" | Wrong key, or the key has the wrong rights | Copy the key again from slskd's configuration. It must be allowed to search and download. |
| The script says "nothing answered at ..." | Wrong address, or slskd is not running | Open the slskd address in a browser (it needs `http://` at the start). Docker: `docker compose ps`. |
| Searches work and a play starts in Ether, but SlskSource logs no `/play/` request (Health says "Ether was given play links ... but opened none") | Ether is not allowed to reach the play host, or cannot reach that address | The log line `play links go to ...` and Health name the host. In Ether open Plugins > SlskSource > Permissions and allow that local host (Ether lists blocked hosts there). Check Ether can reach that address; if not, set `SLSKSOURCE_PUBLIC_URL` to one it can. |
| SlskSource runs inside gluetun's network (`network_mode: service:gluetun`) and plays never open | Links point at an address Ether cannot use | Set `SLSKSOURCE_PUBLIC_URL=http://gluetun:7010` and allow the local host `gluetun` under Plugins > SlskSource > Permissions. |
| Health says "slskd is not logged in to Soulseek" | Wrong Soulseek name or password, or Soulseek is down | Fix the login in slskd's web page and wait a minute. |
| The same, and slskd runs behind a VPN or proxy | The VPN is down, or the proxy address, port or login is wrong, or the proxy cannot reach Soulseek | Look at `journalctl -u slskd -n 50` (Docker: `docker compose logs slskd gluetun`). Check the proxy values. For a proxy name with several addresses, run `sudo slskd-proxy-pick PROXY-HOST PORT --repick`. Test the proxy from another tool first. |
| slskd cannot connect at all after you set up the kill switch | The kill switch lists the wrong DNS server, proxy networks or port, or the wrong uid | Run `sudo nft list table inet slskd_killswitch` and compare with `grep nameserver /etc/resolv.conf`, `getent ahostsv4 YOUR-PROXY-HOST` and `id -u slskd`. To test without it, `sudo systemctl stop slskd-killswitch` (slskd is then not protected until you start it again). |
| Health says "slskd answered 401" and/or both folders "cannot be read", with paths like `/var/lib/slskd/...` on a Docker install | A value typed or saved on the plugin page overrides this install (older versions pre-filled the page with defaults that are wrong in Docker). Health now says which values come from the plugin page | Open SlskSource's settings in Ether and clear the address, API key and both folder fields, then save. Empty means "use this install's values". Or delete `settings.json` in the state folder (`data/slsksource`) and restart. |
| The log shows slskd timing out, or the installer says slskd did not log in, behind a proxy or VPN | This machine's outbound firewall blocks the proxy: Privado SOCKS needs TCP 1080, OpenVPN needs UDP/TCP 1194 | Allow that port from this machine to the provider, then restart slskd (Docker: `docker compose restart`). |
| Searches work, but plays fail with "the file did not arrive" on a new Soulseek account | Some peers only send to users who share something, or cannot connect in (proxy or VPN without a forwarded port) | Sharing something may help: share a folder in slskd (the installer's "share downloads" answer) and forward the Soulseek port if your VPN offers one. Other peers often work, so try another release. |
| Docker with gluetun: searches fail or time out after the VPN restarted (gluetun crashed, `docker restart`, or only gluetun was recreated) | slskd shares gluetun's network and keeps the old one until it restarts. `docker compose restart gluetun` or a full `docker compose up -d` restart it for you; a restart Docker did by itself does not | Run `docker compose restart slskd` (with the same `-f` files, or the saved `COMPOSE_FILE`). |
| Health says a folder "cannot be read" | Wrong folder path, or the service user cannot open it | Use the full path of slskd's downloads and incomplete folders. Give the service user the group that owns them, then run the script again. |
| Ether says the plugin is blocked or the play link fails | The grant for the local host is missing, or the address is wrong | Allow the local host from [the layout table](docs/reference.md#pick-your-layout) in the plugin's permissions. When Ether runs on another machine or in Docker, set `SLSKSOURCE_PUBLIC_URL`. |
| Ether in Docker (bridge mode) cannot reach SlskSource at `127.0.0.1` | In bridge mode `127.0.0.1` is Ether's own container | Put SlskSource on Ether's network (`docker-compose.ether-network.yml`, [details](docs/reference.md#ether-in-docker-details)) or use the machine's LAN address. |
| Ether's outbound proxy is on and SlskSource is unreachable or the play link fails | Ether sends a Docker name (for example `slsksource`) to its proxy. Loopback and plain private addresses are bypassed already | Add `slsksource` to "Names that stay on this network" in Ether's Settings > Outbound internet. |
| Ether says "unauthorized" (HTTP 401) | The token in the address is missing or wrong | Add the plugin again with the exact address the script printed. |
| Searches find nothing | A rare album, or the search budget is used up, or slskd is not logged in | Try a more common album. Wait a few minutes. Check the health line above. |
| The first play is slow | A search takes about 5 to 6 seconds, and a slow peer takes up to 20 seconds to start sending | Wait. SlskSource asks a second peer when the first stays silent. Slow starts are normal on Soulseek. |
| You changed `SLSKSOURCE_SLSKD_API_KEY`, `SLSKSOURCE_SLSKD_URL` or `SLSKSOURCE_DOWNLOADS_DIR` (or the Docker `.env`) and Health still shows the old values, or the script says settings from a saved file win | Once settings were saved through Ether (`/ether/configure`), the saved `settings.json` in the state folder wins over environment variables | Delete `/var/lib/slsksource/settings.json` (or `settings.json` in `SLSKSOURCE_STATE_DIR`), restart the service, then set the options again in Ether. |

## Hide your address (VPN or SOCKS5 proxy)

On Soulseek, every peer you search or download from sees your IP address. A VPN or proxy shows them the provider's address instead, so route all of slskd's traffic through it and make sure it cannot go out any other way. A VPN encrypts and can forward an incoming port (50300). A SOCKS5 proxy only hides your address: it does not encrypt, and peers cannot connect in, but searching and downloading still work. Many VPN providers include a SOCKS5 proxy. Use a VPN when you can. `scripts/install.sh` sets up either one.

### Docker with gluetun (a VPN with a kill switch)

gluetun is a VPN client in a container. slskd runs inside its network, and its firewall blocks all slskd traffic while the VPN is down.

1. Copy `vpn.env.example` to `vpn.env` and fill in your provider's settings ([vpn.env.example](vpn.env.example) has an OpenVPN and a WireGuard example and links to gluetun's provider list). `chmod 600 vpn.env`.
2. The host needs `/dev/net/tun`. On Proxmox, in an unprivileged container, add these two lines to `/etc/pve/lxc/<id>.conf` on the Proxmox host (container features `nesting=1,keyctl=1`) and restart the container: `lxc.cgroup2.devices.allow: c 10:200 rwm` and `lxc.mount.entry: /dev/net/tun dev/net/tun none bind,create=file`.
3. Start: `docker compose -f docker-compose.yml -f docker-compose.vpn.yml up -d --build`. SlskSource talks to slskd at `http://gluetun:5030`; the slskd web page stays on `127.0.0.1:5030`. If your provider forwards a port, see `FIREWALL_VPN_INPUT_PORTS` at the end of `vpn.env.example`.
4. Check: `docker compose exec gluetun wget -qO- https://ifconfig.me` should print the provider's address, not yours.

### Docker with a SOCKS5 proxy

Put `SOCKS5_HOST`, `SOCKS5_PORT` (default 1080), `SOCKS5_USERNAME` and `SOCKS5_PASSWORD` in `.env`, then `docker compose -f docker-compose.yml -f docker-compose.socks5.yml up -d --build`. Caveat: it publishes only the web page (no incoming port) and has no kill switch, so nothing stops slskd going out directly if you remove the setting. Prefer gluetun.

### systemd with a SOCKS5 proxy

`scripts/install.sh --hide socks5` sets up the proxy, an nftables kill switch and a helper that picks a working proxy address, when it installs slskd itself. For a slskd that already runs, follow [docs/manual-install.md](docs/manual-install.md#systemd-with-a-socks5-proxy-and-a-kill-switch).

### Using Ether's built-in proxy (Settings > Outbound internet)

Ether has its own proxy setting (http, https or socks5). It does **not** hide your Soulseek traffic: it carries only Ether's own web requests (indexers, add-ons and plugins, Live TV, debrid, Usenet), and Soulseek traffic goes from slskd straight to the network, never through Ether. Plugins cannot read Ether's proxy setting either. So switching on Ether's proxy alone leaves slskd on your own address. What you can do is give slskd the same proxy:

1. In Ether, open Settings > Outbound internet and look at the proxy address.
2. It starts with `socks5://` (for example `socks5://proxy.example.com:1080`): give slskd the same host, port and login.
   - Installer: `SOCKS5_PASSWORD=... ./scripts/install.sh --hide socks5 --socks-host proxy.example.com --socks-port 1080 --socks-user NAME`.
   - Docker by hand: put the same values in `SOCKS5_HOST`, `SOCKS5_PORT`, `SOCKS5_USERNAME`, `SOCKS5_PASSWORD` in `.env` and use `docker-compose.socks5.yml` (above).
3. It starts with `http://` or `https://` (for example gluetun's `http://gluetun:8888`): slskd cannot use an HTTP proxy. Use the same VPN account in slskd's own gluetun instead (`docker-compose.vpn.yml`, above). Or, with a gluetun image that has a SOCKS5 server (`qmcgaw/gluetun:latest`, `SOCKS5_ENABLED=on`; not in v3.41), point slskd at `gluetun:1080`. That only works when slskd's container is on that gluetun's Docker network, and the installer does not set it up.
4. Ether's preset "Gluetun with SOCKS enabled" (`socks5://gluetun:1080`) is that same case: slskd can share it the way step 3 describes.

Ether's proxy and SlskSource together: Ether always reaches `127.0.0.1` and plain private addresses (like `192.168.1.20`) directly. When Ether reaches SlskSource by a Docker name (`slsksource`, bridge mode) and the proxy's "Stremio addons and plugins" switch is on, add `slsksource` to "Names that stay on this network" on that page, or Ether sends its calls to SlskSource through the proxy and they fail.

## Good to know

### Sharing

slskd shares only the folders listed under `shares` in its own configuration (empty by default in slskd); SlskSource never changes that list.

- The reference setup (`deploy/slskd.yml.example`) shares the downloads folder and deletes downloads after 30 days.
- The Docker route shares nothing unless you add `SLSKD_SHARED_DIR` to `docker-compose.yml`, or `shares` to `data/slskd/slskd.yml` (the installer asks).
- To share nothing extra, keep the downloads and incomplete folders off the list.

Some Soulseek users do not send files to people who share nothing, so a few downloads may be slower. The choice is yours, in slskd.

### Privacy

The service logs to the system journal (Docker: the container log): the search words you or your Music plugin send, the Soulseek usernames of the people you download from, file names, and request paths. It never logs the slskd API key or the token. Anyone who can read your journal can read this.

Soulseek shows other users your username and what you search for and download, as with any client. A VPN or proxy hides your address, not your username.

The env file holds the API key and the token, so it is readable by root only (mode 600).

### Lawful use

Use SlskSource only for music you have the right to have. What you download is your responsibility, and so is what you share. Laws differ by country.

## Update

Get the new version of this repository, then run `sudo ./scripts/setup.sh --binary PATH` again (without `--binary` if it builds). Your token and settings stay; the service restarts, which only interrupts plays in progress. In Ether, press "Check for update" on the plugin if the version changed. Docker: `git pull`, then `docker compose up -d --build` (with gluetun or a SOCKS5 proxy, give the same `-f` files you started with, for example `docker compose -f docker-compose.yml -f docker-compose.vpn.yml up -d --build`; if the installer saved `COMPOSE_FILE` in `.env`, plain `docker compose up -d --build` is enough); `docker compose pull` updates slskd. Afterwards press "Check for update" on the SlskSource plugin in Ether so it shows the new version. To go back, run the script again with `--binary` pointing at the old program file. slskd is pinned to 0.26.2 (a released version, not `latest`): raise it on purpose.

## Uninstall

`./scripts/install.sh --uninstall` (or `sudo ./scripts/setup.sh --uninstall`). It removes the service, the program file, the env file, the saved settings and the service user. slskd and your downloaded music stay. Then remove the plugin in Ether. Docker: it runs `docker compose down`; the `data` folder holds your downloads and stays until you delete it.

## More

- [docs/manual-install.md](docs/manual-install.md): install slskd and SlskSource by hand, the Docker route by hand, the SOCKS5 kill switch.
- [docs/reference.md](docs/reference.md): addresses per layout, every setting, slskd settings, Ether in Docker.
- [docs/development.md](docs/development.md): build, test, manifest and routes.

License: GPL-3.0-only.
