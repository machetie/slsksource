#!/usr/bin/env bash
# SlskSource guided installer. Run it on the machine that will run slskd.
#   ./scripts/install.sh                 asks a few questions, then does everything
#   bash <(curl -fsSL https://raw.githubusercontent.com/machetie/slsksource/main/scripts/install.sh)
#   ./scripts/install.sh --dry-run       shows what it would write and run, changes nothing
#   ./scripts/install.sh --uninstall     undoes what it added (your downloads stay)
# Two routes: Docker (slskd + SlskSource in containers) or systemd (slskd program file + SlskSource service).
# Every question has a flag or an environment variable, so --non-interactive works too: see --help.
set -euo pipefail

PROG=install.sh # not basename "$0": that is a file descriptor number in the bash <(curl ...) form
REPO_URL="${INSTALL_REPO_URL:-https://github.com/machetie/slsksource}"
TARBALL_URL="${INSTALL_TARBALL_URL:-https://codeload.github.com/machetie/slsksource/tar.gz/refs/heads/main}"
SLSKD_VERSION=0.26.2

# ---- answers (flag or environment variable) ----
DIR="${INSTALL_DIR:-}"
MODE="${INSTALL_MODE:-}"                      # docker | systemd
ETHER_WHERE="${INSTALL_ETHER:-}"              # local | docker | remote   (a, b, c)
ETHER_CONTAINER="${INSTALL_ETHER_CONTAINER:-}"
ETHER_NETWORK="${ETHER_DOCKER_NETWORK:-}"
LAN_ADDR="${INSTALL_LAN_ADDRESS:-}"
ROUTE="${INSTALL_ROUTE:-}"                    # package | address
ETHER_URL="${ETHER_URL_FOR_PAIRING:-}"
PAIRING_CODE="${ETHER_PAIRING_CODE:-}"
SOULSEEK_USER="${SOULSEEK_USERNAME:-}"
SOULSEEK_PASS="${SOULSEEK_PASSWORD:-}"
HIDE="${INSTALL_HIDE:-}"                      # vpn | socks5 | none
VPN_PROVIDER="${INSTALL_VPN_PROVIDER:-}"      # privado | other
VPN_USER="${OPENVPN_USER:-}"
VPN_PASS="${OPENVPN_PASSWORD:-}"
VPN_COUNTRIES="${SERVER_COUNTRIES:-Netherlands}"
SOCKS_HOST="${SOCKS5_HOST:-}"
SOCKS_PORT="${SOCKS5_PORT:-}"
SOCKS_USER="${SOCKS5_USERNAME:-}"
SOCKS_PASS="${SOCKS5_PASSWORD:-}"
SHARE="${INSTALL_SHARE:-}"                    # yes | no
KEEP_DAYS="${INSTALL_KEEP_DAYS:-}"
COMPOSE_EXTRA="${INSTALL_COMPOSE_EXTRA:-}"    # test hook: one more compose file
SLSKD_KEY="${SLSKSOURCE_SLSKD_API_KEY:-}"     # systemd route, slskd that already runs
DOWNLOADS_DIR="${SLSKSOURCE_DOWNLOADS_DIR:-}"
INCOMPLETE_DIR="${SLSKSOURCE_INCOMPLETE_DIR:-}"
SLSKD_ZIP="${INSTALL_SLSKD_ZIP:-}"
SLSKD_SHA256="${INSTALL_SLSKD_SHA256:-}"
BINARY=""
PREFIX="${INSTALL_PREFIX:-}"                  # test mode (systemd route): every file under this folder
NON_INTERACTIVE="${INSTALL_NON_INTERACTIVE:-0}"
ASSUME_YES="${INSTALL_YES:-0}"
DRY_RUN=0
UNINSTALL=0
WAIT_SECS="${INSTALL_WAIT_SECS:-90}"
SLSKD_TMPD=""

usage() {
	cat <<USAGE
Usage: $PROG [options]

Guided installer for SlskSource and slskd. It asks a few questions (each shows its default in
[brackets]) and then does everything. With --non-interactive it asks nothing: give every answer
as a flag or environment variable.

  --dir DIR              where the SlskSource files are (default: this checkout, else ~/slsksource;
                         when run from the curl one-liner it downloads the repo there first)
  --docker | --systemd   the route (default: Docker if "docker compose" works, else systemd, which needs root)
  --ether local|docker|remote
                         where Ether runs: local = on this machine as a program or in Docker with host
                         networking (a); docker = in Docker bridge mode on this machine (b); remote =
                         another machine (c)
  --ether-container NAME Ether's container name for "docker" (default ether)
  --ether-network NAME   Ether's Docker network (found with docker inspect when left out; env ETHER_DOCKER_NETWORK)
  --lan-address ADDR     this machine's address as Ether sees it (for "remote", and systemd + "docker")
  --package | --by-address
                         install SlskSource in Ether as a package (pairing, recommended) or add it by address
  --ether-url URL        package route: Ether's address as SlskSource sees it   (env ETHER_URL_FOR_PAIRING)
  --pairing-code CODE    package route: the one-use code from Ether (env ETHER_PAIRING_CODE; the env is safer)
  --soulseek-user NAME   Soulseek name (a new name makes a free account)       (env SOULSEEK_USERNAME)
  --soulseek-password P  Soulseek password: prefer the environment variable    (env SOULSEEK_PASSWORD)
  --hide vpn|socks5|none hide your address from Soulseek peers (vpn is Docker only)
  --vpn-provider privado|other   with --hide vpn; --vpn-user NAME (env OPENVPN_USER),
                         password in env OPENVPN_PASSWORD, --vpn-countries LIST (default Netherlands)
  --socks-host HOST --socks-port PORT --socks-user NAME   with --hide socks5; password in env SOCKS5_PASSWORD
  --share yes|no         share your downloads folder on Soulseek (default yes)
  --keep-days N          delete finished downloads after N days (default 30)
  --slskd-key KEY        systemd route, a slskd that already runs: its API key (env SLSKSOURCE_SLSKD_API_KEY)
  --downloads-dir DIR --incomplete-dir DIR   systemd route, a slskd that already runs: its folders
  --binary PATH          systemd route: a ready slsksource binary (else setup.sh builds it with Go)
  --slskd-zip FILE       systemd route: use this slskd zip instead of downloading it
  --slskd-sha256 HEX     systemd route: check the slskd zip against this digest
  --compose-extra FILE   Docker route: one more compose file (used by the tests)
  --non-interactive      never ask; fail if an answer is missing
  --yes                  answer yes to confirmations
  --dry-run              print every file it would write and command it would run; change nothing
  --uninstall            undo what this script added (Docker: docker compose down; downloads and data/ stay)
  --prefix DIR           test mode (systemd route): put every file under DIR, start nothing
  -h, --help             this text
USAGE
}

say() { printf '%s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

ORIG_ARGS=("$@")
while [ $# -gt 0 ]; do
	case "$1" in
	--dir) DIR=${2:?--dir needs a folder}; shift 2 ;;
	--docker) MODE=docker; shift ;;
	--systemd) MODE=systemd; shift ;;
	--ether) ETHER_WHERE=${2:?}; shift 2 ;;
	--ether-container) ETHER_CONTAINER=${2:?}; shift 2 ;;
	--ether-network) ETHER_NETWORK=${2:?}; shift 2 ;;
	--lan-address) LAN_ADDR=${2:?}; shift 2 ;;
	--package) ROUTE=package; shift ;;
	--by-address) ROUTE=address; shift ;;
	--ether-url) ETHER_URL=${2:?}; shift 2 ;;
	--pairing-code) PAIRING_CODE=${2:?}; shift 2 ;;
	--soulseek-user) SOULSEEK_USER=${2:?}; shift 2 ;;
	--soulseek-password) SOULSEEK_PASS=${2:?}; shift 2 ;;
	--hide) HIDE=${2:?}; shift 2 ;;
	--vpn-provider) VPN_PROVIDER=${2:?}; shift 2 ;;
	--vpn-user) VPN_USER=${2:?}; shift 2 ;;
	--vpn-countries) VPN_COUNTRIES=${2:?}; shift 2 ;;
	--socks-host) SOCKS_HOST=${2:?}; shift 2 ;;
	--socks-port) SOCKS_PORT=${2:?}; shift 2 ;;
	--socks-user) SOCKS_USER=${2:?}; shift 2 ;;
	--share) SHARE=${2:?}; shift 2 ;;
	--keep-days) KEEP_DAYS=${2:?}; shift 2 ;;
	--slskd-key) SLSKD_KEY=${2:?}; shift 2 ;;
	--downloads-dir) DOWNLOADS_DIR=${2:?}; shift 2 ;;
	--incomplete-dir) INCOMPLETE_DIR=${2:?}; shift 2 ;;
	--binary) BINARY=${2:?}; shift 2 ;;
	--slskd-zip) SLSKD_ZIP=${2:?}; shift 2 ;;
	--slskd-sha256) SLSKD_SHA256=${2:?}; shift 2 ;;
	--compose-extra) COMPOSE_EXTRA=${2:?}; shift 2 ;;
	--prefix) PREFIX=${2:?}; shift 2 ;;
	--non-interactive) NON_INTERACTIVE=1; shift ;;
	--yes | -y) ASSUME_YES=1; shift ;;
	--dry-run) DRY_RUN=1; shift ;;
	--uninstall) UNINSTALL=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; die "unknown option: $1" ;;
	esac
done
PREFIX=${PREFIX%/}

[ "$(uname -s)" = Linux ] || die "this script is for Linux."

# ---- 0. find the checkout, or fetch it (the curl one-liner) ----
SELF_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" 2>/dev/null && pwd || true)
if [ -n "$SELF_DIR" ] && [ -f "$SELF_DIR/../docker-compose.yml" ] && [ -f "$SELF_DIR/../go.mod" ]; then
	ROOT=$(cd "$SELF_DIR/.." && pwd)
else
	DIR=${DIR:-$HOME/slsksource}
	if [ "$DRY_RUN" = 1 ]; then
		say "[dry-run] not inside a checkout: would fetch $REPO_URL (git clone, else the main tarball) into $DIR and run its scripts/install.sh again."
		exit 0
	fi
	if [ ! -f "$DIR/scripts/install.sh" ]; then
		say "Fetching SlskSource into $DIR ..."
		if command -v git >/dev/null 2>&1; then
			git clone --depth 1 "$REPO_URL" "$DIR" || die "git clone failed."
		else
			command -v curl >/dev/null 2>&1 && command -v tar >/dev/null 2>&1 || die "need git, or curl and tar, to fetch the repository."
			mkdir -p "$DIR"
			curl -fsSL "$TARBALL_URL" | tar -xz --strip-components=1 -C "$DIR" || die "downloading the repository failed."
		fi
	fi
	exec bash "$DIR/scripts/install.sh" "${ORIG_ARGS[@]}"
fi
DIR=$ROOT
cd "$ROOT"

# ---- helpers ----
interactive() { [ "$NON_INTERACTIVE" != 1 ] && [ -t 0 ]; }

confirm() { # confirm "question" default(y|n)
	local q=$1 def=${2:-y} ans
	if [ "$ASSUME_YES" = 1 ]; then return 0; fi
	if ! interactive; then [ "$def" = y ]; return; fi
	read -r -p "$q [$([ "$def" = y ] && echo Y/n || echo y/N)] " ans
	ans=${ans:-$def}
	case "$ans" in y | Y | yes | YES) return 0 ;; *) return 1 ;; esac
}

ask() { # ask VAR "question" default  (a value already in VAR is kept, nothing is asked)
	local __var=$1 q=$2 def=${3:-} ans
	if [ -n "${!__var}" ]; then return; fi
	if ! interactive; then printf -v "$__var" '%s' "$def"; return; fi
	read -r -p "$q${def:+ [$def]} " ans
	printf -v "$__var" '%s' "${ans:-$def}"
}

ask_secret() { # ask_secret VAR "question"  (nothing is shown while typing)
	local __var=$1 q=$2 ans
	if [ -n "${!__var}" ]; then return; fi
	interactive || return 0
	read -r -s -p "$q " ans
	echo
	printf -v "$__var" '%s' "$ans"
}

need() { # need VAR what  -> die in non-interactive mode when VAR is empty
	[ -n "${!1}" ] || die "$2 is needed (flag or environment variable; see --help)."
}

gen() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

# Hide the value of secret-looking lines in what a dry run prints.
redact() {
	sed -E 's/^([[:space:]]*[A-Za-z0-9_-]*([Pp][Aa][Ss][Ss][Ww][Oo][Rr][Dd]|[Tt][Oo][Kk][Ee][Nn]|[Kk][Ee][Yy])[A-Za-z0-9_]*[=:])[[:space:]]*[^[:space:]#].*/\1 ***/'
}

run() { # run cmd args...  (dry-run: print it, do not run it)
	if [ "$DRY_RUN" = 1 ]; then
		printf '[dry-run] run:'
		printf ' %q' "$@"
		printf '\n'
	else
		"$@"
	fi
}

put() { # put FILE MODE  (content on stdin)  writes the file, mode set before the content
	local f=$1 mode=$2 tmp
	if [ "$DRY_RUN" = 1 ]; then
		printf '[dry-run] write %s (mode %s):\n' "$f" "$mode"
		redact | sed 's/^/    | /'
		return
	fi
	mkdir -p "$(dirname "$f")"
	tmp=$(mktemp "$f.XXXXXX")
	chmod "$mode" "$tmp"
	cat >"$tmp"
	mv -f "$tmp" "$f"
}

envq() { # a value safe for a compose .env line (single quotes keep $ literal)
	case "$1" in
	*\'* | *$'\n'*) die "a value has a single quote or a line break, which a Docker .env file cannot hold safely. Use another password." ;;
	esac
	case "$1" in
	*[!A-Za-z0-9_./:@%+,=-]*) printf "'%s'" "$1" ;;
	*) printf '%s' "$1" ;;
	esac
}

set_env() { # set_env FILE KEY VALUE: change or add one line; other lines stay
	local f=$1 k=$2 v=$3 tmp
	if [ "$DRY_RUN" = 1 ]; then
		case $k in
		*PASSWORD* | *KEY* | *TOKEN* | *CODE*) printf '[dry-run] set %s in %s: ***\n' "$k" "$f" ;;
		*) printf '[dry-run] set %s in %s: %s\n' "$k" "$f" "$v" ;;
		esac
		return
	fi
	tmp=$(mktemp "$f.XXXXXX")
	chmod 600 "$tmp"
	V=$(envq "$v") K=$k awk 'BEGIN{k=ENVIRON["K"]; v=ENVIRON["V"]; done=0}
		index($0, k "=") == 1 { print k "=" v; done=1; next }
		{ print }
		END { if (!done) print k "=" v }' "$f" >"$tmp"
	mv -f "$tmp" "$f"
	chmod 600 "$f"
}

env_value() { # env_value FILE KEY
	[ -f "$1" ] || return 0
	grep -E "^$2=" "$1" | tail -n 1 | cut -d= -f2- | sed -e "s/^'//" -e "s/'\$//" || true
}

lan_guess() {
	ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<NF;i++) if($i=="src"){print $(i+1); exit}}' || true
}

sed_esc() { printf '%s' "$1" | sed -e 's/[\\&|]/\\&/g'; }
yaml_q() { printf '"%s"' "$(printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')"; }

docker_ok() { command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; }

# ---- the route ----
UN_DOCKER=0
UN_SD=0
if [ -z "$MODE" ] && [ "$UNINSTALL" = 1 ]; then
	# Undo whatever is found; --docker or --systemd limits it to one.
	# only when this checkout has containers (a systemd-only machine may still have an .env)
	[ -f "$ROOT/.env" ] && docker_ok && [ -n "$(docker compose --project-directory "$ROOT" ps -aq 2>/dev/null)" ] && UN_DOCKER=1
	{ [ -f "$PREFIX/etc/slsksource/slsksource.env" ] || [ -f "$PREFIX/etc/slskd/created-by-install" ]; } && UN_SD=1
	MODE=docker
	[ "$UN_SD" != 1 ] || MODE=systemd
else
	if [ -z "$MODE" ]; then
		if docker_ok; then DEF=1; else DEF=2; fi
		say "How should slskd and SlskSource run?"
		say "  1) Docker (containers; no root needed if you may use docker)"
		say "  2) systemd (slskd program file and a SlskSource service; needs root)"
		CH=""
		ask CH "Choose 1 or 2:" "$DEF"
		case "$CH" in 1) MODE=docker ;; 2) MODE=systemd ;; *) die "choose 1 or 2." ;; esac
	fi
	[ "$MODE" != docker ] || UN_DOCKER=1
	[ "$MODE" != systemd ] || UN_SD=1
fi
case "$MODE" in docker | systemd) ;; *) die "route must be docker or systemd (got: $MODE)." ;; esac

if [ "$UN_SD" = 1 ] && [ -z "$PREFIX" ] && [ "$DRY_RUN" != 1 ] && [ "$(id -u)" -ne 0 ]; then
	command -v sudo >/dev/null 2>&1 || die "the systemd route needs root. Run this as root."
	say "The systemd route needs root. Running again with sudo ..."
	exec sudo -E bash "$ROOT/scripts/install.sh" "${ORIG_ARGS[@]}"
fi

# ======================================================================================
# uninstall
# ======================================================================================
if [ "$UNINSTALL" = 1 ]; then
	say "This undoes what install.sh added. Your downloaded music and data/ are kept."
	kept=""
	if [ "$UN_DOCKER" = 1 ] && [ -f "$ROOT/.env" ] && docker_ok; then
		confirm "Stop and remove the SlskSource and slskd containers (docker compose down)?" y || { say "Nothing was changed."; exit 0; }
		run docker compose --project-directory "$ROOT" down
		kept="$ROOT/.env"
		[ ! -f "$ROOT/vpn.env" ] || kept="$kept, $ROOT/vpn.env"
		[ ! -d "$ROOT/data" ] || kept="$kept, $ROOT/data/"
		if [ "$DRY_RUN" = 1 ]; then
			say "Would remove the containers. Would keep: $kept."
		else
			say "Containers removed. Kept: $kept (delete them by hand if you want them gone)."
		fi
	fi
	if [ "$UN_SD" = 1 ]; then
		SLSKD_MARK="$PREFIX/etc/slskd/created-by-install"
		confirm "Remove the SlskSource service and, if this script installed it, slskd (units, program, settings)?" "$([ "$DRY_RUN" = 1 ] && echo y || echo n)" || { say "Nothing was changed."; exit 0; }
		if [ -f "$SLSKD_MARK" ] || [ -f "$PREFIX/etc/systemd/system/slskd.service" ]; then
			if [ -z "$PREFIX" ]; then
				run systemctl disable --now slskd.service 2>/dev/null || true
				run systemctl disable --now slskd-killswitch.service 2>/dev/null || true
				run nft delete table inet slskd_killswitch 2>/dev/null || true
			fi
			run rm -f "$PREFIX/etc/systemd/system/slskd.service" "$PREFIX/etc/systemd/system/slskd-killswitch.service"
			run rm -rf "$PREFIX/etc/systemd/system/slskd.service.d"
			run rm -f "$PREFIX/usr/local/sbin/slskd-proxy-pick"
			run rm -rf "$PREFIX/opt/slskd"
			run rm -f "$PREFIX/etc/slskd/slskd.yml" "$PREFIX/etc/slskd/killswitch.nft"
			if [ "$DRY_RUN" != 1 ] && [ -z "$PREFIX" ] && grep -qF '# slskd-proxy-pick' /etc/hosts 2>/dev/null; then
				sed -i '/# slskd-proxy-pick/d' /etc/hosts
			fi
			if [ -z "$PREFIX" ]; then
				if grep -qx user "$SLSKD_MARK" 2>/dev/null; then
					run userdel slskd || true
					if getent group slskd >/dev/null 2>&1; then run groupdel slskd || true; fi
				fi
				run systemctl daemon-reload
			fi
			run rm -f "$SLSKD_MARK"
			rmdir "$PREFIX/etc/slskd" 2>/dev/null || true
			say "slskd removed. Kept: $PREFIX/var/lib/slskd (your downloads)."
		else
			say "No slskd installed by this script was found."
		fi
		SETUP_ARGS=(--uninstall --yes)
		[ -z "$PREFIX" ] || SETUP_ARGS+=(--prefix "$PREFIX" --no-systemd)
		run bash "$ROOT/scripts/setup.sh" "${SETUP_ARGS[@]}"
	fi
	say "Remove the plugin in Ether yourself (Plugins > SlskSource > Remove)."
	exit 0
fi

# ======================================================================================
# questions
# ======================================================================================
say ""
say "SlskSource installer ($MODE route). Press Enter to take the answer in [brackets]."
[ "$DRY_RUN" != 1 ] || say "(dry run: nothing will be written or started)"
say ""

# 2. where does Ether run
if [ -z "$ETHER_WHERE" ]; then
	say "Where does Ether run?"
	say "  a) on THIS machine: as a program, or in Docker with host networking (Ether's default)"
	say "  b) on THIS machine, in Docker in bridge mode (it publishes port 32400 itself)"
	say "  c) on ANOTHER machine"
	CH=""
	ask CH "Choose a, b or c:" a
	case "$CH" in a | A) ETHER_WHERE=local ;; b | B) ETHER_WHERE=docker ;; c | C) ETHER_WHERE=remote ;; *) die "choose a, b or c." ;; esac
fi
case "$ETHER_WHERE" in local | docker | remote) ;; *) die "--ether must be local, docker or remote (got: $ETHER_WHERE)." ;; esac

if [ "$ETHER_WHERE" = docker ] && [ "$MODE" = systemd ]; then
	say "With the systemd route, Ether in Docker reaches SlskSource by this machine's LAN address,"
	say "so this is treated like \"another machine\"."
	ETHER_WHERE=remote
fi

LAN_DEFAULT=$(lan_guess)
if [ "$ETHER_WHERE" = remote ]; then
	ask LAN_ADDR "This machine's address as Ether sees it (for example 192.168.1.20):" "$LAN_DEFAULT"
	need LAN_ADDR "--lan-address (this machine's address as Ether sees it)"
fi

if [ "$ETHER_WHERE" = docker ]; then
	ask ETHER_CONTAINER "Name of Ether's Docker container:" ether
	if [ -z "$ETHER_NETWORK" ]; then
		NETS=""
		if docker_ok; then
			NETS=$(docker inspect "$ETHER_CONTAINER" --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' 2>/dev/null || true)
		fi
		set -- $NETS
		if [ $# -ge 1 ]; then
			say "Ether's container is on the Docker network: $NETS"
			ETHER_NETWORK=$1
			[ $# -eq 1 ] || ask ETHER_NETWORK "Which network should SlskSource join?" "$1"
		else
			warn "could not read the network of a container named $ETHER_CONTAINER (not running, or no access to docker)."
			ask ETHER_NETWORK "Name of Ether's Docker network (docker network ls):" ""
		fi
	fi
	need ETHER_NETWORK "--ether-network (Ether's Docker network)"
fi

# 3. package (pairing) or address
if [ -z "$ROUTE" ]; then
	say ""
	say "How do you add SlskSource to Ether?"
	say "  1) Install the package in Ether and pair (recommended; settings can be changed in Ether)"
	say "  2) Add it by address (paste a link into Ether)"
	CH=""
	ask CH "Choose 1 or 2:" 1
	case "$CH" in 1) ROUTE=package ;; 2) ROUTE=address ;; *) die "choose 1 or 2." ;; esac
fi
case "$ROUTE" in package | address) ;; *) die "route must be package or address." ;; esac

if [ "$ROUTE" = package ]; then
	case "$ETHER_WHERE:$MODE" in
	local:systemd) ETHER_DEFAULT=http://127.0.0.1:32400 ;;
	local:docker) ETHER_DEFAULT="http://${LAN_DEFAULT:-192.168.1.20}:32400" ;;
	docker:*) ETHER_DEFAULT="http://$ETHER_CONTAINER:32400" ;;
	*) ETHER_DEFAULT="" ;;
	esac
	if [ "$ETHER_WHERE:$MODE" = local:docker ]; then
		say "From inside the SlskSource container 127.0.0.1 is the container itself, so the default is this machine's LAN address."
	fi
	ask ETHER_URL "Ether's address as SlskSource will see it:" "$ETHER_DEFAULT"
	need ETHER_URL "--ether-url (Ether's address)"
	case "$ETHER_URL" in http://* | https://*) ;; *) die "the Ether address must start with http:// or https://" ;; esac
	ETHER_URL=${ETHER_URL%/}
	ask_secret PAIRING_CODE "One-use pairing code (Ether > Plugins > SlskSource > Pair; typing is hidden; Enter to skip if already paired):"
	case "$PAIRING_CODE" in *[!A-Za-z0-9_-]*) die "the pairing code has characters a code never has. Copy it again from Ether." ;; esac
fi

# 4. Soulseek account
say ""
say "Soulseek account. A name that does not exist yet creates a free account on first login."
ask SOULSEEK_USER "Soulseek name:" ""
need SOULSEEK_USER "--soulseek-user (Soulseek name)"
ask_secret SOULSEEK_PASS "Soulseek password (typing is hidden):"
need SOULSEEK_PASS "the Soulseek password (env SOULSEEK_PASSWORD)"

# 5. hide the address
if [ -z "$HIDE" ]; then
	say ""
	say "Hide your address from Soulseek peers? Without this, peers see your home address."
	if [ "$MODE" = docker ]; then
		say "  1) VPN with gluetun (Docker; a real VPN with a kill switch)"
	else
		say "  1) VPN with gluetun (Docker route only; not available here)"
	fi
	say "  2) SOCKS5 proxy (many VPN providers include one)"
	say "  3) No, show my address"
	CH=""
	ask CH "Choose 1, 2 or 3:" "$([ "$MODE" = docker ] && echo 1 || echo 3)"
	case "$CH" in
	1) HIDE=vpn ;; 2) HIDE=socks5 ;; 3) HIDE=none ;; *) die "choose 1, 2 or 3." ;;
	esac
fi
case "$HIDE" in vpn | socks5 | none) ;; *) die "--hide must be vpn, socks5 or none." ;; esac
[ "$HIDE" != vpn ] || [ "$MODE" = docker ] || die "the gluetun VPN is Docker only. Use --hide socks5 or none, or the Docker route."

if [ "$HIDE" = vpn ]; then
	if [ -z "$VPN_PROVIDER" ]; then
		say "VPN provider:"
		say "  1) Privado (OpenVPN user and password)"
		say "  2) Another provider (I will edit vpn.env myself)"
		CH=""
		ask CH "Choose 1 or 2:" 1
		case "$CH" in 1) VPN_PROVIDER=privado ;; 2) VPN_PROVIDER=other ;; *) die "choose 1 or 2." ;; esac
	fi
	case "$VPN_PROVIDER" in privado | other) ;; *) die "--vpn-provider must be privado or other." ;; esac
	if [ "$VPN_PROVIDER" = privado ]; then
		ask VPN_USER "Privado OpenVPN user name (Privado account page, not your e-mail login):" ""
		need VPN_USER "--vpn-user (Privado OpenVPN user)"
		ask_secret VPN_PASS "Privado OpenVPN password (typing is hidden):"
		need VPN_PASS "the OpenVPN password (env OPENVPN_PASSWORD)"
	fi
fi

if [ "$HIDE" = socks5 ]; then
	SOCKS_HOST_DEFAULT=""
	if [ "$MODE" = docker ] && command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' 2>/dev/null | grep -qx gluetun; then
		say "A container named gluetun runs here. If its SOCKS5 server is on (gluetun master image, SOCKS5_ENABLED=on),"
		say "its address is gluetun:1080, but the slskd container must then join gluetun's Docker network (see the README)."
		SOCKS_HOST_DEFAULT=gluetun
	fi
	ask SOCKS_HOST "SOCKS5 proxy host name or address:" "$SOCKS_HOST_DEFAULT"
	need SOCKS_HOST "--socks-host"
	ask SOCKS_PORT "SOCKS5 proxy port:" 1080
	ask SOCKS_USER "SOCKS5 user name (empty for none):" ""
	ask_secret SOCKS_PASS "SOCKS5 password (typing is hidden; Enter for none):"
	case "$SOCKS_PORT" in '' | *[!0-9]*) die "the proxy port must be a number." ;; esac
fi

# 6/7. sharing and retention
if [ -z "$SHARE" ]; then
	say ""
	say "Share your downloads folder on Soulseek? The reference setup does. Some peers refuse to send files"
	say "to people who share nothing, so sharing makes more downloads work. Others can fetch what you downloaded."
	if confirm "Share it?" y; then SHARE=yes; else SHARE=no; fi
fi
case "$SHARE" in yes | no) ;; *) die "--share must be yes or no." ;; esac
ask KEEP_DAYS "Delete finished downloads after how many days?" 30
case "$KEEP_DAYS" in '' | *[!0-9]*) die "the number of days must be a whole number." ;; esac
[ "$KEEP_DAYS" -ge 1 ] || die "the number of days must be at least 1."
COMPLETE_MIN=$((KEEP_DAYS * 1440))

# ======================================================================================
# Docker route
# ======================================================================================
docker_route() {
	docker_ok || die "\"docker compose\" does not work here. Install Docker with the compose plugin, or use --systemd."
	[ "$DRY_RUN" = 1 ] || docker info >/dev/null 2>&1 || die "cannot talk to Docker. Is your user in the docker group? (or run this as root)"

	local files="docker-compose.yml" bind=127.0.0.1 public pairing_url=""
	[ "$HIDE" != vpn ] || files="$files:docker-compose.vpn.yml"
	[ "$HIDE" != socks5 ] || files="$files:docker-compose.socks5.yml"
	case "$ETHER_WHERE" in
	local) public=http://127.0.0.1:7010 ;;
	docker) public=http://slsksource:7010; files="$files:docker-compose.ether-network.yml" ;;
	remote) public="http://$LAN_ADDR:7010"; bind=0.0.0.0 ;;
	esac
	[ -z "$COMPOSE_EXTRA" ] || files="$files:$COMPOSE_EXTRA"
	[ "$ROUTE" != package ] || pairing_url=$ETHER_URL

	say "== Docker route: writing settings =="
	if [ "$DRY_RUN" = 1 ]; then
		[ -f "$ROOT/.env" ] || say "[dry-run] run: scripts/make-env.sh   (creates .env with random keys; never overwrites)"
	else
		bash "$ROOT/scripts/make-env.sh" || die "scripts/make-env.sh failed."
	fi
	local target="$ROOT/.env"
	set_env "$target" SOULSEEK_USERNAME "$SOULSEEK_USER"
	set_env "$target" SOULSEEK_PASSWORD "$SOULSEEK_PASS"
	set_env "$target" SLSKSOURCE_BIND "$bind"
	set_env "$target" SLSKSOURCE_PUBLIC_URL "$public"
	set_env "$target" ETHER_URL_FOR_PAIRING "$pairing_url"
	[ -z "$PAIRING_CODE" ] && [ "$ROUTE" = package ] || set_env "$target" ETHER_PAIRING_CODE "$PAIRING_CODE"
	[ "$ETHER_WHERE" != docker ] || set_env "$target" ETHER_DOCKER_NETWORK "$ETHER_NETWORK"
	if [ "$HIDE" = socks5 ]; then
		set_env "$target" SOCKS5_HOST "$SOCKS_HOST"
		set_env "$target" SOCKS5_PORT "$SOCKS_PORT"
		set_env "$target" SOCKS5_USERNAME "$SOCKS_USER"
		set_env "$target" SOCKS5_PASSWORD "$SOCKS_PASS"
	fi
	set_env "$target" COMPOSE_FILE "$files"

	if [ "$HIDE" = vpn ]; then
		if [ "$VPN_PROVIDER" = privado ]; then
			put "$ROOT/vpn.env" 600 <<EOF
# Written by scripts/install.sh. gluetun settings for docker-compose.vpn.yml. Keep private.
VPN_SERVICE_PROVIDER=privado
OPENVPN_USER=$(envq "$VPN_USER")
OPENVPN_PASSWORD=$(envq "$VPN_PASS")
SERVER_COUNTRIES=$(envq "$VPN_COUNTRIES")
EOF
		elif [ ! -f "$ROOT/vpn.env" ]; then
			if [ "$DRY_RUN" = 1 ]; then
				say "[dry-run] run: cp vpn.env.example vpn.env; chmod 600 vpn.env"
			else
				cp "$ROOT/vpn.env.example" "$ROOT/vpn.env"
				chmod 600 "$ROOT/vpn.env"
			fi
		fi
	fi

	# slskd settings with no environment variable: retention and shares (slskd reads ./data/slskd/slskd.yml).
	local yml="$ROOT/data/slskd/slskd.yml" mark="# Written by scripts/install.sh"
	if [ -f "$yml" ] && ! grep -qF "$mark" "$yml"; then
		run cp -p "$yml" "$yml.bak-$(date +%Y%m%d%H%M%S)"
		say "An existing $yml was kept as a .bak copy."
	fi
	if [ "$DRY_RUN" != 1 ]; then
		mkdir -p "$ROOT/data/slskd" "$ROOT/data/downloads" "$ROOT/data/incomplete" "$ROOT/data/slsksource"
	else
		say "[dry-run] run: mkdir -p data/slskd data/downloads data/incomplete data/slsksource"
	fi
	{
		say "$mark. slskd reads this file next to its own settings (see docker-compose.yml for the rest)."
		say "retention:"
		say "  files:"
		say "    complete: $COMPLETE_MIN # minutes: finished downloads are deleted after $KEEP_DAYS days"
		say "    incomplete: 1440 # minutes: unfinished downloads are deleted after 1 day"
		if [ "$SHARE" = yes ]; then
			say "shares:"
			say "  directories:"
			say "    - /downloads"
		fi
	} | put "$yml" 644

	say ""
	if [ "$HIDE" = vpn ] && [ "$VPN_PROVIDER" = other ]; then
		say "== Stopped before starting =="
		say "Edit $ROOT/vpn.env for your VPN provider (see the link inside it), then start with:  docker compose up -d --build"
		say "Then check:  docker compose logs gluetun"
		docker_notes "$public" "$files"
		return
	fi
	say "== Docker route: starting =="
	if [ "$ROUTE" = package ] && [ -n "$PAIRING_CODE" ] && [ -f "$ROOT/data/slsksource/credential" ]; then
		# A new code means a new pairing: a saved credential from an earlier one would win over it.
		say "Removing the old saved pairing (data/slsksource/credential): the new code replaces it."
		run rm -f "$ROOT/data/slsksource/credential" || warn "could not delete data/slsksource/credential (owned by root?): delete it with sudo, then run: docker compose up -d"
	fi
	if [ "$DRY_RUN" = 1 ]; then
		run docker compose --project-directory "$ROOT" up -d --build
		docker_notes "$public" "$files"
		return
	fi
	local blog
	blog=$(mktemp)
	say "Building the SlskSource image (the log is shown only if the build fails) ..."
	if ! docker compose --project-directory "$ROOT" build >"$blog" 2>&1; then
		tail -n 40 "$blog" >&2
		rm -f "$blog"
		die "docker compose build failed (last lines above)."
	fi
	rm -f "$blog"
	docker compose --project-directory "$ROOT" up -d

	local token i=0
	token=$(env_value "$target" SLSKSOURCE_TOKEN)
	say "Waiting for SlskSource (up to $WAIT_SECS s) ..."
	until curl -fsS -m 3 -o /dev/null "http://127.0.0.1:7010/manifest.json" 2>/dev/null; do
		i=$((i + 1))
		if [ "$i" -ge "$WAIT_SECS" ]; then
			docker compose --project-directory "$ROOT" ps >&2 || true
			die "SlskSource did not answer on 127.0.0.1:7010. See: docker compose logs slsksource"
		fi
		sleep 1
	done
	local health=""
	while [ "$i" -lt "$WAIT_SECS" ]; do
		health=$(printf 'header = "X-Ether-Plugin-Credential: %s"\n' "$token" | curl -K - -sS -m 10 "http://127.0.0.1:7010/ether/health" 2>/dev/null || true)
		case "$health" in *'"ok"'*) break ;; esac
		i=$((i + 2))
		sleep 2
	done
	case "$health" in
	*'"ok"'*) say "Health check: ok (slskd is logged in and both folders can be read)." ;;
	*) warn "Health check says: ${health:-no answer}. Soulseek may have refused the login (wrong password, or the name is taken). See: docker compose logs slskd" ;;
	esac

	if [ -n "$pairing_url" ] && [ -n "$PAIRING_CODE" ]; then
		i=0
		local result=""
		while [ "$i" -lt 30 ] && [ -z "$result" ]; do
			local log
			log=$(docker compose --project-directory "$ROOT" logs --no-color slsksource 2>/dev/null || true)
			case "$log" in
			*"paired with Ether"*) result=paired ;;
			*"refused the pairing code"*) result=refused ;;
			esac
			[ -n "$result" ] || { i=$((i + 1)); sleep 1; }
		done
		case "$result" in
		paired)
			say "Paired with Ether at $pairing_url."
			set_env "$target" ETHER_PAIRING_CODE "" # the code is spent
			;;
		refused) warn "Ether refused the pairing code. Codes work once and expire: press Pair in Ether again, put the new code in .env (ETHER_PAIRING_CODE) and run: docker compose up -d" ;;
		*) warn "no pairing answer from Ether at $pairing_url within 30 s. Check the address, then: docker compose logs slsksource" ;;
		esac
	fi
	docker_notes "$public" "$files"
}

docker_notes() {
	local public=$1 token
	token=$(env_value "$ROOT/.env" SLSKSOURCE_TOKEN)
	say ""
	say "== Next steps in Ether =="
	local n=1
	if [ "$ROUTE" = package ]; then
		say "  $n. In Ether: Plugins > SlskSource: enable it if it is off (it is paired when you saw 'Paired with Ether')."
	else
		n=1
		if [ "$DRY_RUN" = 1 ]; then
			say "  $n. Plugins > Add plugin: paste ${public}/manifest.json?token=*** (the token is in .env: SLSKSOURCE_TOKEN), confirm."
		else
			say "  $n. Plugins > Add plugin: paste this address and confirm (keep it private, the end is the password):"
			say "       ${public}/manifest.json?token=$token"
		fi
	fi
	n=$((n + 1))
	case "$ETHER_WHERE" in
	local) say "  $n. SlskSource > Permissions (On your network): allow the local host 127.0.0.1." ;;
	docker) say "  $n. SlskSource > Permissions (On your network): allow the local host slsksource." ;;
	remote) say "  $n. SlskSource > Permissions (On your network): allow the local host $LAN_ADDR." ;;
	esac
	if [ "$ETHER_WHERE" = docker ]; then
		say "     If Ether's Settings > Outbound internet has a proxy on, add slsksource to its Bypass list (a Docker name goes to the proxy otherwise)."
	fi
	n=$((n + 1))
	say "  $n. Use a Music plugin build that plays releases from source plugins (ether-plugin-music pull request 9, until it is released)."
	say ""
	say "Containers are managed with plain: docker compose ps | logs | up -d | down   (COMPOSE_FILE is saved in .env)."
	say "To remove: ./scripts/install.sh --uninstall"
}

# ======================================================================================
# systemd route
# ======================================================================================
slskd_asset() {
	case "$(uname -m)" in
	x86_64 | amd64) echo "slskd-$SLSKD_VERSION-linux-x64.zip" ;;
	aarch64 | arm64) echo "slskd-$SLSKD_VERSION-linux-arm64.zip" ;;
	armv7l | armv6l) echo "slskd-$SLSKD_VERSION-linux-arm.zip" ;;
	*) die "no slskd build for $(uname -m)." ;;
	esac
}

systemd_route() {
	local conf_dir="$PREFIX/etc/slskd" opt="$PREFIX/opt/slskd" var="$PREFIX/var/lib/slskd" units="$PREFIX/etc/systemd/system"
	local sbin="$PREFIX/usr/local/sbin" mark="$PREFIX/etc/slskd/created-by-install"
	command -v curl >/dev/null 2>&1 || die "curl is needed (Debian and Ubuntu: apt install curl)."
	if [ -z "$BINARY" ] && [ ! -x "$ROOT/slsksource" ] && ! command -v go >/dev/null 2>&1; then
		die "no SlskSource program: install Go (see go.mod for the version), or build one elsewhere and pass --binary PATH."
	fi
	if [ "$ETHER_WHERE" = local ] && [ "$ROUTE" = package ] && [ -z "$ETHER_URL" ]; then die "--ether-url is needed for the package route."; fi

	local existing=0 code
	code=$(curl -s -m 4 -o /dev/null -w '%{http_code}' http://127.0.0.1:5030/api/v0/application 2>/dev/null || true)
	case "$code" in 200 | 401 | 403) existing=1 ;; esac

	local key="" dl="" inc="" uid="" nets="" dns=""
	if [ "$existing" = 1 ]; then
		say "A slskd already answers on 127.0.0.1:5030, so this script does not install another one."
		say "Using its API key and folders (it must run on this machine and share them with SlskSource)."
		key=$SLSKD_KEY
		dl=$DOWNLOADS_DIR
		inc=$INCOMPLETE_DIR
		if [ -z "$key" ] && [ -f "$conf_dir/slskd.yml" ] && [ -f "$mark" ]; then
			key=$(awk '/^        key:/ {print $2; exit}' "$conf_dir/slskd.yml")
		fi
		if [ -z "$key" ]; then ask_secret key "slskd API key (typing is hidden):"; fi
		need key "--slskd-key (slskd's API key)"
		ask dl "Folder where slskd puts finished downloads:" /var/lib/slskd/downloads
		ask inc "Folder where slskd puts unfinished downloads:" /var/lib/slskd/incomplete
		if [ "$HIDE" != none ]; then warn "your running slskd keeps its own proxy settings and gets no kill switch from this script. To add them by hand see the README, 'systemd with a SOCKS5 proxy and a kill switch'."; fi
	else
		key=$(gen)
		dl=/var/lib/slskd/downloads
		inc=/var/lib/slskd/incomplete
		# Every tool this part needs, checked before any user or file is created.
		local tool missing=""
		for tool in unzip sha256sum awk getent install; do
			command -v "$tool" >/dev/null 2>&1 || missing="$missing $tool"
		done
		if [ -z "$PREFIX" ]; then
			for tool in systemctl useradd groupadd; do
				command -v "$tool" >/dev/null 2>&1 || missing="$missing $tool"
			done
		fi
		if [ -n "$missing" ] && [ "$DRY_RUN" != 1 ]; then
			die "missing tools:$missing (Debian and Ubuntu: apt install unzip coreutils gawk libc-bin passwd systemd). Install them and run this again."
		fi
		[ -z "$missing" ] || warn "missing tools (a real run would stop):$missing"
		say "== Installing slskd $SLSKD_VERSION =="
		local asset zip="$SLSKD_ZIP"
		asset=$(slskd_asset)
		if [ "$HIDE" = socks5 ]; then
			command -v nft >/dev/null 2>&1 || [ -n "$PREFIX" ] || [ "$DRY_RUN" = 1 ] || die "the kill switch needs nftables (Debian and Ubuntu: apt install nftables)."
			if [ -n "${SLSKD_PROXY_PICK_ADDRS:-}" ]; then
				nets=$(printf '%s\n' $SLSKD_PROXY_PICK_ADDRS | awk -F. 'NF==4{print $1"."$2"."$3".0/24"}' | sort -u | paste -sd, - | sed 's/,/, /g')
			else
				nets=$(getent ahostsv4 "$SOCKS_HOST" 2>/dev/null | awk '{print $1}' | sort -u | awk -F. 'NF==4{print $1"."$2"."$3".0/24"}' | sort -u | paste -sd, - | sed 's/,/, /g' || true)
			fi
			[ -n "$nets" ] || die "could not resolve $SOCKS_HOST to an IPv4 address (needed for the kill switch)."
			dns=$(awk '$1=="nameserver" && $2 ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/ {print $2}' /etc/resolv.conf 2>/dev/null | head -n 2 | paste -sd' ' - || true)
			[ -n "$dns" ] || die "no IPv4 nameserver in /etc/resolv.conf (needed for the kill switch)."
		fi

		# the zip
		if [ -z "$zip" ]; then
			if [ "$DRY_RUN" = 1 ] || [ -n "$PREFIX" ]; then
				say "[$([ "$DRY_RUN" = 1 ] && echo dry-run || echo test mode)] would download https://github.com/slskd/slskd/releases/download/$SLSKD_VERSION/$asset"
			else
				SLSKD_TMPD=$(mktemp -d)
				trap '[ -z "$SLSKD_TMPD" ] || rm -rf "$SLSKD_TMPD"' EXIT
				zip="$SLSKD_TMPD/$asset"
				say "Downloading $asset ..."
				curl -fL --progress-bar -o "$zip" "https://github.com/slskd/slskd/releases/download/$SLSKD_VERSION/$asset" || die "download failed."
			fi
		fi
		if [ -n "$zip" ] && [ -f "$zip" ]; then
			local sum
			sum=$(sha256sum "$zip" | awk '{print $1}')
			if [ -n "$SLSKD_SHA256" ]; then
				[ "$sum" = "$SLSKD_SHA256" ] || die "the slskd zip does not match the digest you gave (got $sum)."
				say "sha256 matches the digest you gave."
			else
				local want=""
				want=$(curl -fsS -m 15 "https://api.github.com/repos/slskd/slskd/releases/tags/$SLSKD_VERSION" 2>/dev/null |
					awk -v n="\"$asset\"" '$1 == "\"name\":" && $2 ~ n { f = 1 } f && /"digest"/ { gsub(/.*sha256:|".*/, ""); print; exit }' || true)
				if [ -n "$want" ] && [ "$want" = "$sum" ]; then
					say "sha256 $sum matches the digest GitHub publishes for the release."
				elif [ -n "$want" ]; then
					die "the slskd zip (sha256 $sum) does not match the digest GitHub publishes ($want)."
				else
					warn "no published digest found. The zip's sha256 is $sum: compare it with the release page if you care."
				fi
			fi
		fi

		# files
		if [ "$DRY_RUN" != 1 ] && [ -z "$PREFIX" ]; then
			getent group slskd >/dev/null || groupadd --system slskd
			if ! id slskd >/dev/null 2>&1; then
				useradd --system --gid slskd --home-dir /var/lib/slskd --no-create-home --shell /usr/sbin/nologin slskd
				# record it now, so --uninstall removes the user even if a later step fails
				mkdir -p "$conf_dir"
				echo user >>"$mark"
			fi
			uid=$(id -u slskd)
		else
			uid=988
			say "[$([ "$DRY_RUN" = 1 ] && echo dry-run || echo test mode)] would create the system user slskd (the kill switch uses its number)."
		fi
		if [ -n "$zip" ] && [ -f "$zip" ]; then
			run mkdir -p "$opt"
			run unzip -oq "$zip" -d "$opt"
			run chmod 0755 "$opt/slskd"
		elif [ "$DRY_RUN" = 1 ]; then
			say "[dry-run] run: unzip the slskd zip into $opt; chmod 0755 $opt/slskd"
		fi
		run mkdir -p "$conf_dir" "$var/data" "$PREFIX$dl" "$PREFIX$inc"
		[ -n "$PREFIX" ] || run chown -R slskd:slskd "$var"

		# slskd.yml from deploy/slskd.yml.example
		{
			sed -e "s|^        key: CHANGE-ME-random-key.*|        key: $(sed_esc "$key")|" \
				-e "s|^  username: CHANGE-ME.*|  username: $(sed_esc "$(yaml_q "$SOULSEEK_USER")")|" \
				-e "s|^  password: CHANGE-ME.*|  password: $(sed_esc "$(yaml_q "$SOULSEEK_PASS")")|" \
				-e "s|^      enabled: false|      enabled: $([ "$HIDE" = socks5 ] && echo true || echo false)|" \
				-e "s|^      address: CHANGE-ME.example.com|      address: $(sed_esc "$(yaml_q "${SOCKS_HOST:-CHANGE-ME.example.com}")")|" \
				-e "s|^      port: 1080|      port: ${SOCKS_PORT:-1080}|" \
				-e "s|^      username: CHANGE-ME|      username: $(sed_esc "$(yaml_q "${SOCKS_USER:-}")")|" \
				-e "s|^      password: CHANGE-ME|      password: $(sed_esc "$(yaml_q "${SOCKS_PASS:-}")")|" \
				-e "s|^    complete: 43200.*|    complete: $COMPLETE_MIN # minutes: finished downloads are deleted after $KEEP_DAYS days|" \
				"$ROOT/deploy/slskd.yml.example" |
				if [ "$SHARE" = yes ]; then cat; else sed -e '/^    - \/var\/lib\/slskd\/downloads$/d' -e 's|^  directories:$|  directories: []|'; fi
		} | put "$conf_dir/slskd.yml" 640
		if [ "$DRY_RUN" != 1 ] && [ -z "$PREFIX" ]; then chown root:slskd "$conf_dir/slskd.yml"; fi

		# units
		local unit_src="$ROOT/deploy/slskd.service"
		if [ "$HIDE" = socks5 ]; then
			sed -e 's/^#After=network-online.target slskd-killswitch.service/After=network-online.target slskd-killswitch.service/' \
				-e 's/^#Requires=slskd-killswitch.service/Requires=slskd-killswitch.service/' "$unit_src" | put "$units/slskd.service" 644
			awk -v nets="$nets" -v dns="$dns" -v port="$SOCKS_PORT" -v uid="$uid" '
				/elements = \{/ { print "    elements = { " nets " } # PROXY_NETS"; next }
				/# DNS_IP/ { n = split(dns, a, " "); for (i = 1; i <= n; i++) { l = $0; sub(/192\.168\.1\.1/, a[i], l); print l } next }
				/# PROXY_PORT/ { sub(/dport 1080/, "dport " port) }
				/meta skuid/ { sub(/skuid 988/, "skuid " uid) }
				{ print }' "$ROOT/deploy/slskd-killswitch.nft.example" | put "$conf_dir/killswitch.nft" 644
			put "$units/slskd-killswitch.service" 644 <"$ROOT/deploy/slskd-killswitch.service"
			if [ "$DRY_RUN" = 1 ]; then
				say "[dry-run] write $sbin/slskd-proxy-pick (from deploy/slskd-proxy-pick.sh, mode 755)"
			else
				mkdir -p "$sbin"
				install -m 755 "$ROOT/deploy/slskd-proxy-pick.sh" "$sbin/slskd-proxy-pick"
			fi
			sed -e "s|CHANGE-ME.example.com 1080|$(sed_esc "$SOCKS_HOST") $SOCKS_PORT|" "$ROOT/deploy/slskd-proxy-pick.conf.example" |
				grep -v '^#' | put "$units/slskd.service.d/proxy-pick.conf" 644
		else
			put "$units/slskd.service" 644 <"$unit_src"
		fi
		if [ "$DRY_RUN" != 1 ]; then
			echo installed >>"$mark"
		fi

		# start
		if [ -z "$PREFIX" ] && [ "$DRY_RUN" != 1 ]; then
			if [ "$HIDE" = socks5 ]; then
				nft -c -f "$conf_dir/killswitch.nft" || die "nftables rejected $conf_dir/killswitch.nft."
				systemctl daemon-reload
				systemctl enable --now slskd-killswitch.service
			else
				systemctl daemon-reload
			fi
			systemctl enable --now slskd.service
		elif [ "$DRY_RUN" = 1 ]; then
			say "[dry-run] run: nft -c -f $conf_dir/killswitch.nft (only with SOCKS5); systemctl daemon-reload; systemctl enable --now slskd-killswitch.service slskd.service"
		else
			say "[test mode] not starting anything."
		fi
		if [ -z "$PREFIX" ] && [ "$DRY_RUN" != 1 ]; then
			say "Waiting for slskd to log in to Soulseek (up to 60 s) ..."
			local i=0 st=""
			while [ "$i" -lt 60 ]; do
				st=$(printf 'header = "X-API-Key: %s"\n' "$key" | curl -K - -sS -m 4 http://127.0.0.1:5030/api/v0/server 2>/dev/null || true)
				case "$st" in *'"isLoggedIn":true'* | *'"isLoggedIn": true'*) break ;; esac
				i=$((i + 2))
				sleep 2
			done
			case "$st" in
			*'"isLoggedIn":true'* | *'"isLoggedIn": true'*) say "slskd is logged in to Soulseek." ;;
			*)
				journalctl -u slskd -n 15 --no-pager >&2 || true
				die "slskd did not log in within 60 s. Last state: ${st:-no answer}. Likely: wrong Soulseek password, or the name is taken by someone else. Fix /etc/slskd/slskd.yml and: systemctl restart slskd"
				;;
			esac
		fi
	fi

	# SlskSource itself
	say ""
	say "== Installing SlskSource (scripts/setup.sh) =="
	local sargs=(--non-interactive --yes --slskd-url http://127.0.0.1:5030 --downloads-dir "$dl" --incomplete-dir "$inc")
	[ -z "$BINARY" ] || sargs+=(--binary "$BINARY")
	[ "$ETHER_WHERE" != remote ] || sargs+=(--ether-host "$LAN_ADDR")
	[ "$ROUTE" != package ] || sargs+=(--ether-url "$ETHER_URL")
	if [ -n "$PREFIX" ]; then
		sargs+=(--prefix "$PREFIX" --no-systemd)
		[ "$existing" = 1 ] || sargs+=(--skip-slskd-check)
	fi
	if [ "$DRY_RUN" = 1 ]; then
		printf '[dry-run] run: SLSKSOURCE_SLSKD_API_KEY=*** %s bash scripts/setup.sh' "$([ -n "$PAIRING_CODE" ] && echo ETHER_PAIRING_CODE=***)"
		printf ' %q' "${sargs[@]}"
		printf '\n'
	else
		SLSKSOURCE_SLSKD_API_KEY=$key ETHER_PAIRING_CODE=$PAIRING_CODE bash "$ROOT/scripts/setup.sh" "${sargs[@]}"
	fi

	say ""
	say "== Next steps in Ether =="
	local host=127.0.0.1
	[ "$ETHER_WHERE" != remote ] || host=$LAN_ADDR
	say "  1. $([ "$ROUTE" = package ] && echo "Plugins > SlskSource: enable it if it is off." || echo "Plugins > Add plugin: paste the address setup.sh printed above (it ends with the password; keep it private).")"
	say "  2. SlskSource > Permissions (On your network): allow the local host $host."
	say "  3. Use a Music plugin build that plays releases from source plugins (ether-plugin-music pull request 9, until it is released)."
	say ""
	say "To remove: sudo ./scripts/install.sh --uninstall"
}

case "$MODE" in
docker) docker_route ;;
systemd) systemd_route ;;
esac
