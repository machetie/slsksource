#!/usr/bin/env bash
# SlskSource setup: installs the service on a Linux machine with systemd.
# Run as root:  sudo ./scripts/setup.sh
# Remove again: sudo ./scripts/setup.sh --uninstall
# Safe to run twice: a second run keeps your token and settings unless you change them.
# It does not install slskd. See the README for that.
set -euo pipefail

PROG=$(basename "$0")
SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

# ---- defaults (each can be set by a flag or by an environment variable) ----
PREFIX="${SETUP_PREFIX:-}"               # test mode: put every file under this folder
NO_SYSTEMD="${SETUP_NO_SYSTEMD:-0}"      # 1: write files and start the binary directly
NON_INTERACTIVE="${SETUP_NON_INTERACTIVE:-0}"
ASSUME_YES="${SETUP_YES:-0}"
UNINSTALL=0
BINARY="${SETUP_BINARY:-}"
ETHER_HOST="${SETUP_ETHER_HOST:-}"       # set when Ether runs on ANOTHER machine
SKIP_SLSKD_CHECK="${SETUP_SKIP_SLSKD_CHECK:-0}"
WAIT_SECS="${SETUP_WAIT_SECS:-30}"

SLSKD_URL="${SLSKSOURCE_SLSKD_URL:-}"
SLSKD_KEY="${SLSKSOURCE_SLSKD_API_KEY:-}"
DOWNLOADS_DIR="${SLSKSOURCE_DOWNLOADS_DIR:-}"
INCOMPLETE_DIR="${SLSKSOURCE_INCOMPLETE_DIR:-}"
LISTEN="${SLSKSOURCE_LISTEN:-}"
TOKEN="${SLSKSOURCE_TOKEN:-}"
# Package route (an .etherpkg installed in Ether): the service dials Ether and pairs with a one-use code.
ETHER_URL="${SLSKSOURCE_ETHER_URL:-}"
PAIRING_CODE="${ETHER_PAIRING_CODE:-}"
PAIR_WAIT_SECS="${SETUP_PAIR_WAIT_SECS:-30}"

SERVICE_USER=slsksource

usage() {
	cat <<USAGE
Usage: $PROG [options]

Installs SlskSource as a systemd service. Without --ether-url it prints the address to paste
into Ether; with it, the service pairs with an Ether that has the SlskSource package installed.
Run it as root. It asks for what it needs; every question can be answered up front.

  --binary PATH          use this slsksource binary (default: ./slsksource next to the
                         checkout, else build from the checkout if Go is installed)
  --slskd-url URL        address of slskd            (env SLSKSOURCE_SLSKD_URL)
  --slskd-key KEY        slskd API key               (env SLSKSOURCE_SLSKD_API_KEY)
                         (a key on the command line shows in the process list: prefer the env
                         variable or the prompt)
  --downloads-dir DIR    slskd's finished downloads  (env SLSKSOURCE_DOWNLOADS_DIR)
  --incomplete-dir DIR   slskd's unfinished downloads (env SLSKSOURCE_INCOMPLETE_DIR)
  --ether-host HOST      Ether runs on ANOTHER machine: the name or address of THIS
                         machine as Ether sees it
  --ether-url URL        package route: the address of Ether (for example
                         http://192.168.1.20:8096); the service dials in and pairs
                         (env SLSKSOURCE_ETHER_URL)
  --pairing-code CODE    the one-use code from Ether > Plugins > SlskSource > Pair
                         (env ETHER_PAIRING_CODE). Not needed on a second run: the
                         saved credential is kept
  --listen ADDR          listen address (default 127.0.0.1:7010; with --ether-host
                         0.0.0.0:7010)
  --non-interactive      never ask; fail if something is missing
  --yes                  answer yes to confirmations
  --skip-slskd-check     do not test the slskd address and key
  --uninstall            remove the service, binary, settings and the service user
                         (slskd and its downloads are not touched)
  --no-systemd           test mode: write files and start the binary directly
  --prefix DIR           test mode: put every file under DIR (use with --no-systemd)
  -h, --help             this text
USAGE
}

say() { printf '%s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

while [ $# -gt 0 ]; do
	case "$1" in
	--binary) BINARY=${2:?--binary needs a path}; shift 2 ;;
	--slskd-url) SLSKD_URL=${2:?}; shift 2 ;;
	--slskd-key) SLSKD_KEY=${2:?}; shift 2 ;;
	--downloads-dir) DOWNLOADS_DIR=${2:?}; shift 2 ;;
	--incomplete-dir) INCOMPLETE_DIR=${2:?}; shift 2 ;;
	--ether-host) ETHER_HOST=${2:?}; shift 2 ;;
	--ether-url) ETHER_URL=${2:?}; shift 2 ;;
	--pairing-code) PAIRING_CODE=${2:?}; shift 2 ;;
	--listen) LISTEN=${2:?}; shift 2 ;;
	--prefix) PREFIX=${2:?}; shift 2 ;;
	--no-systemd) NO_SYSTEMD=1; shift ;;
	--non-interactive) NON_INTERACTIVE=1; shift ;;
	--yes | -y) ASSUME_YES=1; shift ;;
	--skip-slskd-check) SKIP_SLSKD_CHECK=1; shift ;;
	--uninstall) UNINSTALL=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; die "unknown option: $1" ;;
	esac
done

PREFIX=${PREFIX%/}
BIN_PATH="$PREFIX/usr/local/bin/slsksource"
ETC_DIR="$PREFIX/etc/slsksource"
ENV_FILE="$ETC_DIR/slsksource.env"
STATE_DIR="$PREFIX/var/lib/slsksource"
UNIT_FILE="$PREFIX/etc/systemd/system/slsksource.service"
MARKER="$ETC_DIR/created-by-setup"
PID_FILE="$STATE_DIR/slsksource.pid"
LOG_FILE="$STATE_DIR/slsksource.log"
# Where the service itself looks for state (the real path, never the test prefix).
SERVICE_STATE_DIR="$STATE_DIR"

# ---- checks ----
if [ "$(uname -s)" != Linux ]; then die "this script is for Linux."; fi
if [ -z "$PREFIX" ] && [ "$NO_SYSTEMD" != 1 ] && [ "$(id -u)" -ne 0 ]; then
	die "run this as root:  sudo $0"
fi
if [ "$NO_SYSTEMD" != 1 ] && ! command -v systemctl >/dev/null 2>&1; then
	die "systemd was not found. Use the Docker route in the README, or run the binary by hand."
fi
command -v curl >/dev/null 2>&1 || die "curl is needed (Debian and Ubuntu: apt install curl)."

interactive() { [ "$NON_INTERACTIVE" != 1 ] && [ -t 0 ]; }

confirm() { # confirm "question" default(y|n)
	local q=$1 def=${2:-y} ans
	if [ "$ASSUME_YES" = 1 ]; then return 0; fi
	if ! interactive; then [ "$def" = y ]; return; fi
	read -r -p "$q [$([ "$def" = y ] && echo Y/n || echo y/N)] " ans
	ans=${ans:-$def}
	case "$ans" in y | Y | yes | YES) return 0 ;; *) return 1 ;; esac
}

ask() { # ask VAR "question" default
	local __var=$1 q=$2 def=${3:-} ans
	if ! interactive; then
		[ -n "${!__var}" ] || printf -v "$__var" '%s' "$def"
		return
	fi
	read -r -p "$q${def:+ [$def]} " ans
	printf -v "$__var" '%s' "${ans:-$def}"
}

# curl_h "Header: value" curl-args...  The header goes to curl on stdin, never on
# its command line, so a key or token does not show in `ps`.
curl_h() {
	local h=$1
	shift
	h=${h//\\/\\\\}
	h=${h//\"/\\\"}
	printf 'header = "%s"\n' "$h" | curl -K - "$@"
}

ask_secret() { # ask_secret VAR "question"  (nothing is shown while typing)
	local __var=$1 q=$2 ans
	interactive || return 0
	read -r -s -p "$q " ans
	echo
	printf -v "$__var" '%s' "$ans"
}

env_get() { # env_get KEY: value from an existing env file (not sourced, only read)
	[ -f "$ENV_FILE" ] || return 0
	grep -E "^$1=" "$ENV_FILE" | tail -n 1 | cut -d= -f2- || true
}

# ---- uninstall ----
if [ "$UNINSTALL" = 1 ]; then
	say "This removes SlskSource: the service, its program file, its settings and the service user."
	say "slskd and the music it downloaded are not touched. Remove the plugin in Ether yourself."
	confirm "Remove SlskSource now?" n || { say "Nothing was changed."; exit 0; }
	if [ "$NO_SYSTEMD" = 1 ]; then
		if [ -f "$PID_FILE" ]; then
			kill "$(cat "$PID_FILE")" 2>/dev/null || true
		fi
	else
		systemctl disable --now slsksource.service 2>/dev/null || true
		rm -f "$UNIT_FILE"
		systemctl daemon-reload || true
	fi
	rm -f "$BIN_PATH" "$BIN_PATH".new
	# The credential Ether gave when the package paired; the service user's state folder may stay.
	rm -f "$STATE_DIR/credential"
	MADE_USER=$(grep -c '^user$' "$MARKER" 2>/dev/null || true)
	MADE_STATE=$(grep -c '^state$' "$MARKER" 2>/dev/null || true)
	rm -rf "$ETC_DIR"
	if [ "${MADE_STATE:-0}" -gt 0 ]; then
		rm -rf "$STATE_DIR"
	else
		say "Left $STATE_DIR (and the list of found releases in it) in place: this script did not create it."
	fi
	if [ -z "$PREFIX" ] && id "$SERVICE_USER" >/dev/null 2>&1; then
		if [ "${MADE_USER:-0}" -gt 0 ]; then
			userdel "$SERVICE_USER" 2>/dev/null || true
		else
			say "Left the user $SERVICE_USER in place: this script did not create it."
		fi
	fi
	say "SlskSource is removed."
	exit 0
fi

# ---- 1. the binary ----
if [ -z "$BINARY" ]; then
	if [ -x "$SCRIPT_DIR/../slsksource" ]; then
		BINARY="$SCRIPT_DIR/../slsksource"
	elif [ -x "$SCRIPT_DIR/slsksource" ]; then
		BINARY="$SCRIPT_DIR/slsksource"
	elif [ -f "$SCRIPT_DIR/../go.mod" ] && command -v go >/dev/null 2>&1; then
		say "Building SlskSource from this folder (needs a few minutes the first time)..."
		BUILD_DIR=$(mktemp -d)
		trap 'rm -rf "$BUILD_DIR"' EXIT
		(cd "$SCRIPT_DIR/.." && CGO_ENABLED=0 go build -o "$BUILD_DIR/slsksource" ./cmd/slsksource) \
			|| die "the build failed. Check the Go version in go.mod, or pass a ready binary with --binary."
		BINARY="$BUILD_DIR/slsksource"
	else
		die "no binary. Pass one with --binary PATH, or install Go (see go.mod for the version) and run this from the checkout."
	fi
fi
[ -f "$BINARY" ] || die "binary not found: $BINARY"
[ -s "$BINARY" ] || die "binary is empty: $BINARY"
# The binary is never run here to test it: it has no --version flag, and an unknown flag starts the server.

# ---- 2. slskd ----
probe_slskd() { # probe_slskd URL KEY -> sets PROBE_CODE, PROBE_BODY
	PROBE_BODY=$(curl_h "X-API-Key: $2" -sS -m 8 -o - -w '\n%{http_code}' "${1%/}/api/v0/application" 2>/dev/null) || PROBE_BODY=$'\n000'
	PROBE_CODE=${PROBE_BODY##*$'\n'}
	PROBE_BODY=${PROBE_BODY%$'\n'*}
}

[ -n "$SLSKD_URL" ] || SLSKD_URL=$(env_get SLSKSOURCE_SLSKD_URL)
[ -n "$SLSKD_KEY" ] || SLSKD_KEY=$(env_get SLSKSOURCE_SLSKD_API_KEY)
[ -n "$DOWNLOADS_DIR" ] || DOWNLOADS_DIR=$(env_get SLSKSOURCE_DOWNLOADS_DIR)
[ -n "$INCOMPLETE_DIR" ] || INCOMPLETE_DIR=$(env_get SLSKSOURCE_INCOMPLETE_DIR)

if [ -z "$SLSKD_URL" ]; then
	probe_slskd http://127.0.0.1:5030 ""
	if [ "$PROBE_CODE" = 401 ] || [ "$PROBE_CODE" = 200 ]; then
		say "Found slskd at http://127.0.0.1:5030."
		SLSKD_URL=http://127.0.0.1:5030
	else
		say "No slskd answered at http://127.0.0.1:5030."
		say "SlskSource needs slskd (a Soulseek client that runs in the background)."
		say "This script does not install it. Either install slskd first (see the README,"
		say "steps 1 to 3, or use the Docker route) or type the address of a slskd that already runs."
		interactive || die "no slskd address. Pass --slskd-url (and --slskd-key)."
	fi
fi
# No default is offered when nothing answered at the usual address.
ask SLSKD_URL "Address of slskd, for example http://127.0.0.1:5030:" "$SLSKD_URL"
case "$SLSKD_URL" in http://* | https://*) ;; *) die "the slskd address must start with http:// or https:// (got: $SLSKD_URL)" ;; esac
SLSKD_URL=${SLSKD_URL%/}

check_key_chars() {
	case "$1" in
	'' | *[[:space:]\"\'\\\$\`]*) return 1 ;;
	esac
}

tries=0
while :; do
	if [ -z "$SLSKD_KEY" ]; then
		ask_secret SLSKD_KEY "slskd API key (typing is hidden):"
	fi
	check_key_chars "$SLSKD_KEY" || { SLSKD_KEY=""; warn "the API key is empty or has spaces or quote marks."; }
	if [ -n "$SLSKD_KEY" ]; then
		if [ "$SKIP_SLSKD_CHECK" = 1 ]; then break; fi
		probe_slskd "$SLSKD_URL" "$SLSKD_KEY"
		case "$PROBE_CODE" in
		200)
			if printf '%s' "$PROBE_BODY" | grep -Eq '"isLoggedIn" *: *true'; then
				say "slskd answered and is logged in to Soulseek."
			else
				warn "slskd answered, but it is not logged in to Soulseek yet. Set your Soulseek name and password in slskd. SlskSource will work once it is logged in."
			fi
			break ;;
		401 | 403) warn "slskd refused the API key (wrong key, or the key has no rights)." ;;
		000)
			warn "nothing answered at $SLSKD_URL (wrong address, or slskd is not running)."
			if interactive && [ "$tries" -lt 2 ]; then
				ask SLSKD_URL "Address of slskd, for example http://127.0.0.1:5030:" ""
				SLSKD_URL=${SLSKD_URL%/}
			fi ;;
		*) warn "slskd answered with HTTP $PROBE_CODE at $SLSKD_URL." ;;
		esac
		SLSKD_KEY=""
	fi
	tries=$((tries + 1))
	if ! interactive || [ "$tries" -ge 3 ]; then
		die "could not reach slskd with that address and key. Check them, or use --skip-slskd-check to continue anyway."
	fi
done

ask DOWNLOADS_DIR "Folder where slskd puts finished downloads:" "/var/lib/slskd/downloads"
ask INCOMPLETE_DIR "Folder where slskd puts unfinished downloads:" "/var/lib/slskd/incomplete"
[ "${DOWNLOADS_DIR#/}" != "$DOWNLOADS_DIR" ] || die "the downloads folder must be a full path starting with /"
[ "${INCOMPLETE_DIR#/}" != "$INCOMPLETE_DIR" ] || die "the incomplete folder must be a full path starting with /"
for d in "$DOWNLOADS_DIR" "$INCOMPLETE_DIR"; do
	[ -d "$d" ] || warn "folder $d does not exist on this machine. SlskSource plays from files slskd writes there, so slskd must run on THIS machine, or the folders must be mounted here."
done

# ---- sharing: explained once, in plain words ----
if interactive; then
	cat <<'SHARE'

About sharing: slskd is a Soulseek client. On Soulseek people share folders with
each other. slskd shares only the folders listed under "shares" in its own
configuration (the default list is empty). SlskSource never changes that list.
If your downloads folder is on that list, others can fetch what you downloaded.
To share nothing extra, keep your download and incomplete folders off that list.
Some Soulseek users refuse to send files to people who share nothing, so a few
downloads can be slower. That is your choice to make in slskd, not here.
SHARE
fi

# ---- 2b. how is SlskSource added to Ether ----
[ -n "$ETHER_URL" ] || ETHER_URL=$(env_get SLSKSOURCE_ETHER_URL)
if [ -z "$ETHER_URL" ] && [ -z "$PAIRING_CODE" ] && interactive; then
	say ""
	say "How do you add SlskSource to Ether?"
	say "  1) I installed the package in Ether (Plugins > Add > upload the .etherpkg)"
	say "  2) I will paste an address into Ether"
	ROUTE=2
	ask ROUTE "Choose 1 or 2:" "2"
	if [ "$ROUTE" = 1 ]; then
		ask ETHER_URL "Address of Ether, for example http://192.168.1.20:8096:" ""
		ask_secret PAIRING_CODE "Pairing code from Ether (Plugins > SlskSource > Pair; typing is hidden, leave empty if already paired):"
	fi
fi
if [ -n "$PAIRING_CODE" ] && [ -z "$ETHER_URL" ]; then
	die "--pairing-code needs --ether-url (the address of Ether)."
fi
if [ -n "$ETHER_URL" ]; then
	case "$ETHER_URL" in http://* | https://*) ;; *) die "the Ether address must start with http:// or https:// (got: $ETHER_URL)" ;; esac
	ETHER_URL=${ETHER_URL%/}
	case "$PAIRING_CODE" in *[!A-Za-z0-9_-]*) die "the pairing code has characters a code never has. Copy it again from Ether." ;; esac
fi

# ---- 3. where does Ether run ----
if [ -z "$ETHER_HOST" ] && [ -z "$LISTEN" ] && interactive; then
	if ! confirm "Does Ether run on THIS machine?" y; then
		ask ETHER_HOST "Name or address of this machine as Ether sees it (for example 192.168.1.20):" ""
	fi
fi
PORT=7010
if [ -n "$ETHER_HOST" ]; then
	[ -n "$LISTEN" ] || LISTEN="0.0.0.0:$PORT"
else
	[ -n "$LISTEN" ] || LISTEN="127.0.0.1:$PORT"
fi
PORT=${LISTEN##*:}
case "$PORT" in '' | *[!0-9]*) die "the listen address needs a port, like 127.0.0.1:7010 (got: $LISTEN)" ;; esac
LISTEN_HOST=${LISTEN%:*}
case "$LISTEN_HOST" in
127.* | localhost | '[::1]' | '::1') LOOPBACK=1 ;;
*) LOOPBACK=0 ;;
esac
if [ "$LOOPBACK" = 1 ]; then
	ADDR_HOST=127.0.0.1
	PUBLIC_URL=""
else
	[ -n "$ETHER_HOST" ] || ETHER_HOST=$LISTEN_HOST
	case "$ETHER_HOST" in
	0.0.0.0 | '' | '[::]' | '::') die "listening on every address needs --ether-host (the address Ether uses to reach this machine)." ;;
	esac
	ADDR_HOST=$ETHER_HOST
	PUBLIC_URL="http://$ETHER_HOST:$PORT"
fi

# ---- token: reuse on a second run, so the address already in Ether stays valid ----
[ -n "$TOKEN" ] || TOKEN=$(env_get SLSKSOURCE_TOKEN)
if [ -z "$TOKEN" ]; then
	TOKEN=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
fi

# ---- 4. user and folders ----
DL_GROUP=""
if [ -z "$PREFIX" ] && [ "$NO_SYSTEMD" != 1 ]; then
	if ! id "$SERVICE_USER" >/dev/null 2>&1; then
		useradd --system --no-create-home --shell /usr/sbin/nologin "$SERVICE_USER"
		MARK_USER=1
	fi
	if [ -d "$DOWNLOADS_DIR" ]; then
		DL_GROUP=$(stat -c %G "$DOWNLOADS_DIR")
		if [ "$DL_GROUP" != root ] && [ "$DL_GROUP" != UNKNOWN ] && getent group "$DL_GROUP" >/dev/null; then
			usermod -aG "$DL_GROUP" "$SERVICE_USER"
		else
			DL_GROUP=""
		fi
	fi
fi
[ -d "$STATE_DIR" ] || MARK_STATE=1
mkdir -p "$ETC_DIR" "$STATE_DIR" "$(dirname "$BIN_PATH")"
# What this script created is noted, so --uninstall removes only that.
[ "${MARK_USER:-0}" != 1 ] || echo user >>"$MARKER"
[ "${MARK_STATE:-0}" != 1 ] || echo state >>"$MARKER"
if [ -z "$PREFIX" ] && [ "$NO_SYSTEMD" != 1 ]; then
	chown "$SERVICE_USER:$SERVICE_USER" "$STATE_DIR"
	chmod 0700 "$STATE_DIR"
fi

# ---- 5. install the binary (write beside it, then rename) ----
cp "$BINARY" "$BIN_PATH.new"
chmod 0755 "$BIN_PATH.new"
mv -f "$BIN_PATH.new" "$BIN_PATH"

# ---- 6. env file, mode 0600. Our keys are rewritten; any other line is kept. ----
MANAGED="SLSKSOURCE_ETHER_URL ETHER_PAIRING_CODE SLSKSOURCE_LISTEN SLSKSOURCE_TOKEN SLSKSOURCE_STATE_DIR SLSKSOURCE_PUBLIC_URL SLSKSOURCE_SLSKD_URL SLSKSOURCE_SLSKD_API_KEY SLSKSOURCE_DOWNLOADS_DIR SLSKSOURCE_INCOMPLETE_DIR"
NEW_ENV=$(mktemp "$ETC_DIR/.env.XXXXXX")
chmod 0600 "$NEW_ENV"
{
	say "# Written by scripts/setup.sh. Settings Ether cannot deliver (it needs HTTPS) are read from here."
	if [ -f "$ENV_FILE" ]; then
		while IFS= read -r line || [ -n "$line" ]; do
			key=${line%%=*}
			skip=0
			for m in $MANAGED; do [ "$key" = "$m" ] && skip=1; done
			case "$line" in "# Written by scripts/setup.sh"*) skip=1 ;; esac
			[ "$skip" = 1 ] || printf '%s\n' "$line"
		done <"$ENV_FILE"
	fi
	[ -z "$ETHER_URL" ] || say "SLSKSOURCE_ETHER_URL=$ETHER_URL"
	[ -z "$PAIRING_CODE" ] || say "ETHER_PAIRING_CODE=$PAIRING_CODE"
	say "SLSKSOURCE_LISTEN=$LISTEN"
	say "SLSKSOURCE_TOKEN=$TOKEN"
	say "SLSKSOURCE_STATE_DIR=$SERVICE_STATE_DIR"
	[ -z "$PUBLIC_URL" ] || say "SLSKSOURCE_PUBLIC_URL=$PUBLIC_URL"
	say "SLSKSOURCE_SLSKD_URL=$SLSKD_URL"
	say "SLSKSOURCE_SLSKD_API_KEY=$SLSKD_KEY"
	say "SLSKSOURCE_DOWNLOADS_DIR=$DOWNLOADS_DIR"
	say "SLSKSOURCE_INCOMPLETE_DIR=$INCOMPLETE_DIR"
} >"$NEW_ENV"
mv -f "$NEW_ENV" "$ENV_FILE"
chmod 0600 "$ENV_FILE"
say "Wrote $ENV_FILE (readable by root only)."

if [ -f "$STATE_DIR/settings.json" ]; then
	warn "$STATE_DIR/settings.json exists. Settings saved there win over the env file. If you changed the slskd address or key just now, remove that file: rm $STATE_DIR/settings.json"
fi

# A new code means a new pairing: the old saved credential would win over it.
if [ -n "$PAIRING_CODE" ] && [ -f "$STATE_DIR/credential" ]; then
	rm -f "$STATE_DIR/credential"
	say "Removed the old saved pairing; the new code will be used."
fi
START_TS=$(date '+%Y-%m-%d %H:%M:%S')

# ---- 7. start ----
if [ "$NO_SYSTEMD" = 1 ]; then
	if [ -f "$PID_FILE" ]; then
		kill "$(cat "$PID_FILE")" 2>/dev/null || true
		sleep 1
	fi
	(
		set -a
		# shellcheck disable=SC1090
		. "$ENV_FILE"
		set +a
		nohup "$BIN_PATH" >"$LOG_FILE" 2>&1 &
		echo $! >"$PID_FILE"
	)
	say "Started the binary directly (test mode). Log: $LOG_FILE"
else
	PROTECT_HOME=true
	case "$DOWNLOADS_DIR$INCOMPLETE_DIR" in /home/* | */home/*) PROTECT_HOME=read-only ;; esac
	# A unit file that is not ours is kept as .bak before it is replaced.
	if [ -f "$UNIT_FILE" ] && ! grep -q "Ether music source plugin for Soulseek" "$UNIT_FILE"; then
		cp -p "$UNIT_FILE" "$UNIT_FILE.bak"
		warn "$UNIT_FILE was not written by this script; the old copy is kept as $UNIT_FILE.bak."
	fi
	{
		say "[Unit]"
		say "Description=SlskSource (Ether music source plugin for Soulseek, through slskd)"
		say "After=network-online.target"
		say "Wants=network-online.target"
		say ""
		say "[Service]"
		say "Type=simple"
		say "User=$SERVICE_USER"
		say "Group=$SERVICE_USER"
		[ -z "$DL_GROUP" ] || say "SupplementaryGroups=$DL_GROUP"
		say "EnvironmentFile=$ENV_FILE"
		say "ExecStart=$BIN_PATH"
		say "Restart=on-failure"
		say "RestartSec=5"
		say "NoNewPrivileges=true"
		say "PrivateTmp=true"
		say "ProtectSystem=strict"
		say "ProtectHome=$PROTECT_HOME"
		say "ReadWritePaths=$STATE_DIR"
		say "ReadOnlyPaths=$ETC_DIR"
		say "MemoryMax=200M"
		say ""
		say "[Install]"
		say "WantedBy=multi-user.target"
	} >"$UNIT_FILE"
	systemctl daemon-reload
	systemctl enable slsksource.service >/dev/null 2>&1
	systemctl restart slsksource.service
	say "Started the slsksource service."
	if [ -d "$DOWNLOADS_DIR" ] && command -v runuser >/dev/null 2>&1; then
		for d in "$DOWNLOADS_DIR" "$INCOMPLETE_DIR"; do
			[ ! -d "$d" ] || runuser -u "$SERVICE_USER" -- test -r "$d" -a -x "$d" 2>/dev/null \
				|| warn "the user $SERVICE_USER cannot read $d. Give it the group that owns the folder, or loosen the folder's permissions, then run this script again."
		done
	fi
fi

# ---- 8. wait until it answers ----
BASE="http://$LISTEN_HOST:$PORT"
case "$LISTEN_HOST" in 0.0.0.0 | '[::]' | '::' | '') BASE="http://127.0.0.1:$PORT" ;; esac
i=0
until curl -fsS -m 3 -o /dev/null "$BASE/manifest.json" 2>/dev/null; do
	i=$((i + 1))
	if [ "$i" -ge "$WAIT_SECS" ]; then
		if [ "$NO_SYSTEMD" = 1 ]; then
			warn "last lines of $LOG_FILE:"
			tail -n 10 "$LOG_FILE" >&2 || true
		else
			warn "see why with:  journalctl -u slsksource -n 30"
		fi
		die "the service did not answer at $BASE within $WAIT_SECS seconds."
	fi
	sleep 1
done
say "The service answers at $BASE."
HEALTH=$(curl_h "X-Ether-Plugin-Credential: $TOKEN" -sS -m 10 "$BASE/ether/health" 2>/dev/null || true)
case "$HEALTH" in
*'"ok"'*) say "Health check: ok (slskd is logged in and both folders can be read)." ;;
*) warn "Health check says: ${HEALTH:-no answer}. Fix what it names (the README table 'Something is wrong' helps), then run this script again." ;;
esac

# ---- 8b. pairing ----
# service_log prints what the service logged since it was started here.
service_log() {
	if [ "$NO_SYSTEMD" = 1 ]; then
		cat "$LOG_FILE" 2>/dev/null || true
	else
		journalctl -u slsksource.service --since "$START_TS" --no-pager 2>/dev/null || true
	fi
}
PAIRED=0
if [ -n "$ETHER_URL" ]; then
	i=0
	RESULT=""
	while [ "$i" -lt "$PAIR_WAIT_SECS" ]; do
		LOG=$(service_log)
		case "$LOG" in
		*"paired with Ether"*) RESULT=paired; break ;;
		*"refused the pairing code"*) RESULT=refused; break ;;
		*"waiting for a pairing code"*) RESULT=nocode; break ;;
		esac
		i=$((i + 1))
		sleep 1
	done
	case "$RESULT" in
	paired)
		PAIRED=1
		say "Paired with Ether at $ETHER_URL."
		# The code is spent: do not keep it in the env file.
		if [ -n "$PAIRING_CODE" ]; then
			NEW_ENV=$(mktemp "$ETC_DIR/.env.XXXXXX")
			chmod 0600 "$NEW_ENV"
			grep -v '^ETHER_PAIRING_CODE=' "$ENV_FILE" >"$NEW_ENV" || true
			mv -f "$NEW_ENV" "$ENV_FILE"
			chmod 0600 "$ENV_FILE"
		fi ;;
	refused) warn "Ether refused the pairing code. Codes work once and expire: press Pair in Ether again and run this script with the new code (--pairing-code)." ;;
	nocode) warn "SlskSource is waiting for a pairing code. In Ether press Pair (Plugins > SlskSource), then run this script again with --ether-url $ETHER_URL --pairing-code CODE." ;;
	*) warn "no answer from Ether at $ETHER_URL within $PAIR_WAIT_SECS seconds. Check the address, then see: journalctl -u slsksource -n 30" ;;
	esac
fi

# ---- 9. what to do next ----
if [ -n "$ETHER_URL" ]; then
	if [ "$LOOPBACK" = 1 ]; then
		STEP2='Open SlskSource in the plugin list > Permissions (On your network) and allow the local host 127.0.0.1, so Ether may fetch the play links.'
	else
		STEP2="Open SlskSource in the plugin list > Permissions (On your network) and allow the local host $ETHER_HOST."
	fi
	cat <<DONE

SlskSource is installed ($([ "$PAIRED" = 1 ] && echo "paired with Ether" || echo "NOT paired yet, see above")).

Next, in Ether:
  1. Open SlskSource in the plugin list and enable it if it is off.
  2. $STEP2
  3. Make sure your Music plugin is a version that plays releases from source plugins.
  4. Search for an album in the Music plugin. See "Is it working?" in the README.

To remove it again:  sudo $0 --uninstall
DONE
	[ "$PAIRED" = 1 ] || exit 1
	exit 0
fi
if [ "$LOOPBACK" = 1 ]; then
	STEP2='Open SlskSource in the plugin list > Permissions (On your network) and allow the local host 127.0.0.1.'
else
	STEP2='If Ether refuses the play address, see "Something is wrong" in the README.'
fi
cat <<DONE

SlskSource is installed.

Paste this address into Ether (Plugins > Add plugin):

  http://$ADDR_HOST:$PORT/manifest.json?token=$TOKEN

Keep it private: the token at the end is the password.

Next, in Ether:
  1. Plugins > Add plugin, paste the address, confirm.
  2. $STEP2
  3. Make sure your Music plugin is a version that plays releases from source plugins.
  4. Search for an album in the Music plugin. See "Is it working?" in the README.

To remove it again:  sudo $0 --uninstall
DONE
