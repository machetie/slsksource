# SlskSource reference

Details behind the [README](../README.md): the address table for each layout, why settings come from an env file, every setting, and the slskd values that matter.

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

- "Pairing address" matters only for the package route. "Local host to allow" is set in Ether on the plugin's permissions page ("On your network").
- When SlskSource listens on more than loopback, always set `SLSKSOURCE_TOKEN`.
- On Linux, `http://host.docker.internal:32400` does not work from the container without extra setup: use the LAN address.

## Ether in Docker details

Ether's own Docker example uses `network_mode: host`. Then Ether sees the machine's own `127.0.0.1`, and SlskSource at `127.0.0.1:7010` works with no changes. For the package route from the Docker route, give the pairing address as the machine's LAN address (for example `http://192.168.1.20:32400`), because inside the SlskSource container `127.0.0.1` is the container itself.

Ether in bridge mode (Docker Desktop, or when Plex already uses port 32400 on the host) cannot reach `127.0.0.1` on the host. Put SlskSource on Ether's Docker network:

1. Find Ether's network: `docker inspect ether --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}'` (replace `ether` with your Ether container's name). `scripts/install.sh` does this for you.
2. In `.env`, set:

   ```text
   ETHER_DOCKER_NETWORK=<the network name>
   SLSKSOURCE_PUBLIC_URL=http://slsksource:7010
   ETHER_URL_FOR_PAIRING=http://ether:32400
   ```

   `ETHER_URL_FOR_PAIRING` is only for the package route. Use Ether's container name and port.
3. Start with the extra file: `docker compose -f docker-compose.yml -f docker-compose.ether-network.yml up -d --build`. SlskSource is now reachable from Ether as `http://slsksource:7010`.
4. In Ether, allow the local host `slsksource` (permissions, "On your network"). A name and port such as `slsksource:7010` is also accepted. For the add-by-address route, paste `http://slsksource:7010/manifest.json?token=YOUR-TOKEN`.
5. If you use Ether's outbound proxy (Settings > Outbound internet), add `slsksource` to "Names that stay on this network" on that page: Ether would send the Docker name to the proxy, and the request fails.

When Ether runs in bridge mode and SlskSource runs with systemd, use the machine's LAN address instead: listen on `0.0.0.0`, set a token, and use `http://192.168.1.20:7010` as the public URL.

## Why settings come from the env file (add-by-address route)

This applies only to the add-by-address route. In the package (pairing) route, settings you save in Ether reach the service through the pairing connection, with no HTTPS needed.

Ether only sends a plugin its settings over HTTPS (a secure address). The add-by-address route uses plain HTTP on your own network, so the settings are read from the env file instead, and the Ether settings page for SlskSource cannot change them. To change a setting, edit the env file (or run the script again) and restart the service. If you do set up HTTPS (`SLSKSOURCE_TLS_CERT` and `SLSKSOURCE_TLS_KEY`), Ether saves the settings you type in its plugin page, and those saved settings win over the env file.

## Settings reference

The script and the Docker route write these for you. Set them in the env file (`/etc/slsksource/slsksource.env`, example: [deploy/slsksource.env.example](../deploy/slsksource.env.example); Docker: `docker-compose.yml` and `.env`). The service reads them when it starts. A value that is not understood or out of range is logged and the default is used.

| Variable | Default | Meaning |
| --- | --- | --- |
| `SLSKSOURCE_SLSKD_URL` | `http://127.0.0.1:5030` | Address of slskd. Docker: `http://slskd:5030` (with VPN `http://gluetun:5030`). |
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

The slskd address, API key and both folders can also be filled in on the plugin page in Ether. A field left empty there uses the variable above, then the default. A value typed on the page wins over the variable (and is kept in `settings.json` in the state folder), so on Docker leave those four fields empty. From 0.3.2 the page no longer pre-fills them; a saved value equal to the old pre-filled default (`http://127.0.0.1:5030`, `/var/lib/slskd/downloads`, `/var/lib/slskd/incomplete`) is ignored when the variable is set to something else, and Health and the log say where each value came from. Settings saved with other values stay. To go back to the env file, delete `settings.json` and restart.

### Docker `.env` keys

All keys, with comments, are in [.env.example](../.env.example). They feed `docker-compose.yml` and the add-on files. Two work differently from the table above:

- `SLSKSOURCE_BIND` (default `127.0.0.1`): the host address SlskSource's port is published on. Use `0.0.0.0` when Ether is on another machine.
- `SLSKSOURCE_PUBLIC_URL` (default `http://127.0.0.1:7010`): as in the table above.

`ETHER_URL_FOR_PAIRING` becomes `SLSKSOURCE_ETHER_URL`. `make-env.sh` fills in `SLSKD_API_KEY`, `SLSKD_WEB_PASSWORD` (the login for slskd's own web page, user `slskd`), `SLSKSOURCE_TOKEN`, and your own `SLSK_UID` and `SLSK_GID` (the user and group the containers run as). `ETHER_DOCKER_NETWORK` is needed by `docker-compose.ether-network.yml` only; `SOCKS5_HOST`, `SOCKS5_PORT` (default 1080), `SOCKS5_USERNAME` and `SOCKS5_PASSWORD` by `docker-compose.socks5.yml` only.

## slskd settings that matter

The reference values are in [deploy/slskd.yml.example](../deploy/slskd.yml.example), which has the values and comments. The Docker route sets the same things with `SLSKD_*` variables in `docker-compose.yml`. What each one is for:

| Setting | Why |
| --- | --- |
| `web.ip_address` | The slskd web page and API answer on this machine only. |
| `web.https.disabled` | Plain HTTP on loopback is enough; nothing leaves the machine. |
| `web.authentication.api_keys.slsksource` | SlskSource's key (`role: administrator`). Its `cidr` (`127.0.0.1/32`) stops anyone else on your network using it. |
| `soulseek.username`, `soulseek.password` | Yours. A new name creates a free account. |
| `soulseek.listen_port` | `50300`: the port peers connect to. Forward it on your router or VPN. Useless behind a SOCKS5 proxy. |
| `soulseek.connection.proxy` | Switch on and fill in for a SOCKS5 proxy. |
| `directories.downloads` | Finished downloads. SlskSource reads this folder (`SLSKSOURCE_DOWNLOADS_DIR`). |
| `directories.incomplete` | Unfinished downloads. SlskSource plays from here while a file is still arriving (`SLSKSOURCE_INCOMPLETE_DIR`). |
| `shares.directories` | What others may fetch from you. Remove it to share nothing. |
| `retention.files.complete` | Minutes until finished downloads are deleted (`43200` = 30 days), so the disk does not fill. Docker has no variable for this: use `slskd.yml`. |
| `retention.files.incomplete` | Minutes until abandoned partial files are deleted (`1440` = 1 day). |
| `remote_configuration` | `false`: nobody can change slskd's config through its API. |
