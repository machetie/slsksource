# Install by hand

The easy way is `scripts/install.sh` (see the [README](../README.md)). This page is for doing each step yourself, or for when something goes wrong. Addresses for your layout and every setting are in [reference.md](reference.md).

## Install slskd (systemd)

`scripts/install.sh` does this for you. By hand:

1. Download the pinned slskd (0.26.2, the version `scripts/install.sh` installs and `docker-compose.yml` pins; a released version, not `latest`) for your machine from <https://github.com/slskd/slskd/releases>: `slskd-VERSION-linux-x64.zip`, or `slskd-VERSION-linux-arm64.zip` on a 64-bit ARM machine. Unpack it into `/opt/slskd`.
2. Make the user and folders:

   ```sh
   sudo useradd --system --home-dir /var/lib/slskd --no-create-home --shell /usr/sbin/nologin slskd
   sudo install -d -o slskd -g slskd -m 750 /var/lib/slskd/data /var/lib/slskd/downloads /var/lib/slskd/incomplete
   sudo install -d -o root -g slskd -m 750 /etc/slskd
   sudo chown slskd:slskd /var/lib/slskd
   ```

3. Copy [deploy/slskd.yml.example](../deploy/slskd.yml.example) to `/etc/slskd/slskd.yml`. Fill in the `CHANGE-ME` values: your Soulseek name and password, and an API key (`head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'`). Then:

   ```sh
   sudo chown root:slskd /etc/slskd/slskd.yml && sudo chmod 640 /etc/slskd/slskd.yml
   ```

4. Copy [deploy/slskd.service](../deploy/slskd.service) to `/etc/systemd/system/`, then `sudo systemctl daemon-reload && sudo systemctl enable --now slskd`.
5. Check that it logged in: open `http://127.0.0.1:5030` on that machine, or run `journalctl -u slskd -n 30`.

Keep the API key. SlskSource needs it. What each value in the example file does: [reference.md](reference.md#slskd-settings-that-matter).

## Install SlskSource with setup.sh (systemd)

Use this when slskd already runs, or after the section above.

1. Have slskd installed and logged in to Soulseek, with an API key. In slskd's configuration the key sits under `web.authentication.api_keys` in `slskd.yml` (or use the `SLSKD_API_KEY` setting).
2. Get this repository onto the machine (`git clone`, or unpack the download). Put the `slsksource` program file next to it (download `slsksource-<version>-linux-<arch>` and `sha256sums` from the release page <https://github.com/machetie/slsksource/releases/latest>, check it with `sha256sum -c --ignore-missing sha256sums`, and pass it with `--binary PATH`), or have Go installed (the version named in `go.mod`, newer than Debian's packaged Go) so the script can build one. You need `git` for the clone, and root (the commands say `sudo`; on a minimal Debian run them as root or `apt install sudo`).
3. Run the script as root:

   ```sh
   sudo ./scripts/setup.sh
   ```

   It looks for slskd, asks for its address and API key (what you type for the key is hidden), asks where slskd keeps its downloads, makes a random token, installs and starts the service, and checks that it answers. Running it twice is safe: it keeps your token and settings.
4. The script ends by printing one address that looks like `http://127.0.0.1:7010/manifest.json?token=...`. You need it only for the add-by-address route. The package route does not use it.

Package route: add `--ether-url http://<ether>:<port> --pairing-code <code>` (the pairing address from [reference.md](reference.md#pick-your-layout)). The script waits up to 30 seconds for "Paired with Ether". When Ether runs on another machine, add `--ether-host <address of this machine>`.

Other options: `--binary PATH` (use a ready program file), `--non-interactive`, `--uninstall`. Run `./scripts/setup.sh --help` for all of them.

## Docker route by hand

This starts slskd and SlskSource together. You need Docker with the compose plugin.

1. Make the settings file. This writes `.env` with a random slskd API key, slskd web password and SlskSource token, and your user and group numbers. It never overwrites an existing `.env`, and it does not print the secrets:

   ```sh
   ./scripts/make-env.sh
   ```

2. Open `.env` in an editor and fill in your Soulseek name and password (`SOULSEEK_USERNAME`, `SOULSEEK_PASSWORD`). The other keys are explained in [.env.example](../.env.example) and in [reference.md](reference.md#docker-env-keys).
3. Make the folders the containers share, as your own user:

   ```sh
   mkdir -p data/slskd data/downloads data/incomplete data/slsksource
   ```

4. Start both:

   ```sh
   docker compose up -d --build
   ```

   To add a VPN, a proxy or Ether's network, add the extra compose files with `-f`, for example `docker compose -f docker-compose.yml -f docker-compose.vpn.yml up -d --build`. Or set `COMPOSE_FILE=docker-compose.yml:docker-compose.vpn.yml` in `.env`, and plain `docker compose up -d` uses them.
5. Check that both run: `docker compose ps`, then `curl http://127.0.0.1:7010/manifest.json`.
6. Connect it to Ether. Package route: install the package and press Pair in Ether, put `ETHER_URL_FOR_PAIRING` and `ETHER_PAIRING_CODE` in `.env` (Ether's address as the container sees it, see [the layout table](reference.md#pick-your-layout)), run `docker compose up -d`, and allow the local host from the table. Add-by-address route: the address is `http://127.0.0.1:7010/manifest.json?token=YOUR-TOKEN` (the `SLSKSOURCE_TOKEN` value in `.env`). If Ether runs on another machine, see the notes in `.env.example`. Ether in Docker bridge mode: see [reference.md](reference.md#ether-in-docker-details).

By default `docker-compose.yml` lists no shared folders, so the Docker route shares nothing on Soulseek. To share, add `SLSKD_SHARED_DIR` to `docker-compose.yml`, or `shares` to `data/slskd/slskd.yml`.

slskd's file retention has no environment variable. To delete old downloads, put `retention.files.complete` and `retention.files.incomplete` (minutes) in `data/slskd/slskd.yml`, the same as in `deploy/slskd.yml.example`.

## Install SlskSource by hand (advanced)

Use this only if you do not want to use the script or Docker.

1. Get the program: download `slsksource-<version>-linux-<arch>` and `sha256sums` from the release page <https://github.com/machetie/slsksource/releases/latest>, verify, and use it as `slsksource` below. Or build it (needs the Go version in `go.mod`, newer than Debian's): `go build -o slsksource ./cmd/slsksource`.
2. Create a user and the folders, and install the program:

   ```sh
   sudo useradd --system --no-create-home --shell /usr/sbin/nologin slsksource
   sudo install -d -o slsksource -g slsksource -m 700 /var/lib/slsksource
   sudo install -d -m 755 /etc/slsksource
   sudo install -m 755 slsksource /usr/local/bin/slsksource
   ```

3. Make the settings file `/etc/slsksource/slsksource.env` (mode 600, see [deploy/slsksource.env.example](../deploy/slsksource.env.example) and the [settings table](reference.md#settings-reference)). It needs at least `SLSKSOURCE_TOKEN`, `SLSKSOURCE_SLSKD_URL`, `SLSKSOURCE_SLSKD_API_KEY`, `SLSKSOURCE_DOWNLOADS_DIR` and `SLSKSOURCE_INCOMPLETE_DIR`. The env file holds the API key and the token, so keep it readable by root only (the script does this).
4. Let the service user read slskd's download folders (add it to the group that owns them: `sudo usermod -aG GROUP slsksource`).
5. Copy [deploy/slsksource.service](../deploy/slsksource.service) to `/etc/systemd/system/`, change its `SupplementaryGroups=` line to that group (or delete the line), then `sudo systemctl enable --now slsksource`.

## systemd with a SOCKS5 proxy and a kill switch

`install.sh --hide socks5` does these steps only when it installs slskd itself. With a slskd that already runs, do them by hand. Why a kill switch: a SOCKS5 proxy only hides your address while slskd uses it; the firewall rule stops slskd going out any other way.

1. Fill in the `soulseek.connection.proxy` block in `/etc/slskd/slskd.yml` (see [deploy/slskd.yml.example](../deploy/slskd.yml.example)): `enabled: true`, the proxy's address and port, and its login.
2. Copy [deploy/slskd-killswitch.nft.example](../deploy/slskd-killswitch.nft.example) to `/etc/slskd/killswitch.nft` and edit it. It allows slskd to reach only this machine, your DNS server and the proxy. Fill in:
   - `SLSKD_UID` (the number in `meta skuid`): `id -u slskd`.
   - `DNS_IP` (two lines): the server in `grep nameserver /etc/resolv.conf`.
   - `PROXY_NETS` (the `elements` line): the proxy's addresses from `getent ahostsv4 YOUR-PROXY-HOST`. Write `/24` networks around them, because a proxy name often points at several servers that change.
   - `PROXY_PORT` (the `dport 1080` line): the proxy's port.
3. Copy [deploy/slskd-killswitch.service](../deploy/slskd-killswitch.service) to `/etc/systemd/system/` and run `sudo systemctl enable --now slskd-killswitch`. In `/etc/systemd/system/slskd.service` uncomment the two `slskd-killswitch` lines so slskd never starts without the rule, then `sudo systemctl daemon-reload && sudo systemctl restart slskd`.
4. Verify the kill switch. This must fail (time out), because the slskd user may not reach the internet directly:

   ```sh
   sudo -u slskd curl -m5 https://example.com
   ```

   Also check that slskd is logged in: `journalctl -u slskd -n 30`.

To see the rules or test without them: `sudo nft list table inet slskd_killswitch`; `sudo systemctl stop slskd-killswitch` (slskd is then not protected until you start it again).

### Proxy pick

A proxy name often resolves to several addresses, and slskd keeps retrying the first one even when it is down. `scripts/install.sh` installs a small helper, [deploy/slskd-proxy-pick.sh](../deploy/slskd-proxy-pick.sh) (settings: [deploy/slskd-proxy-pick.conf.example](../deploy/slskd-proxy-pick.conf.example)), as `/usr/local/sbin/slskd-proxy-pick`, run before slskd starts. It tries each address with a TCP connection and pins one that answers in `/etc/hosts` (on a line ending `# slskd-proxy-pick`). Run `sudo slskd-proxy-pick PROXY-HOST PORT --repick` to choose again.
