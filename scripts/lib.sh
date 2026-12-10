# shellcheck shell=bash
# Helpers shared by install.sh, setup.sh and make-env.sh. Sourced, never run.
# Reads these variables when they are set: NON_INTERACTIVE and ASSUME_YES (1 = yes).

say() { printf '%s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

interactive() { [ "${NON_INTERACTIVE:-0}" != 1 ] && [ -t 0 ]; }

confirm() { # confirm "question" default(y|n)
	local q=$1 def=${2:-y} ans
	if [ "${ASSUME_YES:-0}" = 1 ]; then return 0; fi
	if ! interactive; then [ "$def" = y ]; return; fi
	read -r -p "$q [$([ "$def" = y ] && echo Y/n || echo y/N)] " ans
	ans=${ans:-$def}
	case "$ans" in y | Y | yes | YES) return 0 ;; *) return 1 ;; esac
}

# ask [-a] VAR "question" default
# A value already in VAR is kept and nothing is asked. With -a the question is asked anyway
# when interactive (the default is then typically the current value); without a terminal
# a value already in VAR is still kept, else the default is taken.
ask() {
	local always=0
	if [ "${1:-}" = -a ]; then always=1; shift; fi
	local __var=$1 q=$2 def=${3:-} ans
	if [ "$always" = 0 ] && [ -n "${!__var}" ]; then return; fi
	if ! interactive; then
		[ -n "${!__var}" ] || printf -v "$__var" '%s' "$def"
		return
	fi
	read -r -p "$q${def:+ [$def]} " ans
	printf -v "$__var" '%s' "${ans:-$def}"
}

# ask_secret VAR "question": nothing is shown while typing; a value already in VAR is kept.
ask_secret() {
	local __var=$1 q=$2 ans
	if [ -n "${!__var}" ]; then return; fi
	interactive || return 0
	read -r -s -p "$q " ans
	echo
	printf -v "$__var" '%s' "$ans"
}

# 48 hex characters (24 random bytes): letters and digits only, safe in sed and in env files.
gen() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

# curl_h "Header: value" curl-args...  The header goes to curl on stdin, never on
# its command line, so a key or token does not show in `ps`.
curl_h() {
	local h=$1
	shift
	h=${h//\\/\\\\}
	h=${h//\"/\\\"}
	printf 'header = "%s"\n' "$h" | curl -K - "$@"
}

# Env files (Docker .env, slsksource.env). One quoting rule: a value with anything outside
# letters, digits and _ . / : @ % + , = - is written in single quotes (which also keep $ literal
# for docker compose); a value with a single quote or a line break is refused.
env_quote() {
	case "$1" in
	*\'* | *$'\n'*) die "a value has a single quote or a line break, which an env file cannot hold safely. Use another password." ;;
	esac
	case "$1" in
	*[!A-Za-z0-9_./:@%+,=-]*) printf "'%s'" "$1" ;;
	*) printf '%s' "$1" ;;
	esac
}

env_get() { # env_get FILE KEY: the value in an env file (read, never sourced); quotes removed
	[ -f "$1" ] || return 0
	grep -E "^$2=" "$1" | tail -n 1 | cut -d= -f2- | sed -e "s/^'//" -e "s/'\$//" || true
}

env_set() { # env_set FILE KEY VALUE: change or add one line (mode 600); other lines stay
	local f=$1 k=$2 v=$3 tmp
	tmp=$(mktemp "$f.XXXXXX")
	chmod 600 "$tmp"
	V=$(env_quote "$v") K=$k awk 'BEGIN{k=ENVIRON["K"]; v=ENVIRON["V"]; done=0}
		index($0, k "=") == 1 { print k "=" v; done=1; next }
		{ print }
		END { if (!done) print k "=" v }' "$f" >"$tmp"
	mv -f "$tmp" "$f"
	chmod 600 "$f"
}

# wait_until DESC SECONDS CMD...: run CMD once a second until it succeeds (return 0) or SECONDS
# of real time have passed (return 1). A non-empty DESC prints "Waiting for DESC (up to N s) ...".
# CMD's output is discarded: have it set a variable when you need more than yes or no.
wait_until() {
	local desc=$1 secs=$2 end
	shift 2
	[ -z "$desc" ] || say "Waiting for $desc (up to $secs s) ..."
	end=$((SECONDS + secs))
	while :; do
		if "$@" >/dev/null 2>&1; then return 0; fi
		[ "$SECONDS" -lt "$end" ] || return 1
		sleep 1
	done
}
