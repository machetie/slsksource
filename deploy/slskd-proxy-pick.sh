#!/usr/bin/env bash
# Pins ONE working address of a SOCKS5 proxy host in /etc/hosts, so slskd does not keep retrying a dead one.
# Many proxy names resolve to several servers and slskd tries only the first. Run before slskd starts:
#   ExecStartPre=+/usr/local/sbin/slskd-proxy-pick PROXY-HOST PORT      (see deploy/slskd-proxy-pick.conf.example)
# By hand:  sudo slskd-proxy-pick PROXY-HOST PORT --repick     (forget the pinned address and choose again)
# The pinned line ends with "# slskd-proxy-pick". Remove that line to undo. Never fails the start of slskd:
# when no address answers it says so and exits 0 (the kill switch keeps slskd off the open internet anyway).
# Test hooks: HOSTS_FILE (default /etc/hosts), SLSKD_PROXY_PICK_ADDRS (skip DNS: space separated addresses).
set -euo pipefail

HOST=${1:?usage: slskd-proxy-pick PROXY-HOST PORT [--repick]}
PORT=${2:?usage: slskd-proxy-pick PROXY-HOST PORT [--repick]}
REPICK=${3:-}
HOSTS=${HOSTS_FILE:-/etc/hosts}
MARK='# slskd-proxy-pick'

answers() { timeout 3 bash -c "exec 3<>/dev/tcp/$1/$PORT" 2>/dev/null; }

# Rewrite the hosts file in place (same file, so a bind-mounted /etc/hosts keeps working).
rewrite_hosts() { # rewrite_hosts NEWLINE|"" : drops our old line, adds NEWLINE
	local tmp
	tmp=$(mktemp)
	grep -vF "$MARK" "$HOSTS" >"$tmp" || true
	[ -z "${1:-}" ] || printf '%s\n' "$1" >>"$tmp"
	cat "$tmp" >"$HOSTS"
	rm -f "$tmp"
}

old=$(grep -F "$MARK" "$HOSTS" | awk '{print $1}' | head -n 1 || true)
if [ -n "$old" ] && [ "$REPICK" != --repick ] && answers "$old"; then
	echo "slskd-proxy-pick: $HOST stays pinned to $old (it answers on port $PORT)."
	exit 0
fi
[ -z "$old" ] || rewrite_hosts "" # resolve again without our old pin

if [ -n "${SLSKD_PROXY_PICK_ADDRS:-}" ]; then
	addrs=$SLSKD_PROXY_PICK_ADDRS
else
	addrs=$(getent ahostsv4 "$HOST" | awk '{print $1}' | sort -u || true)
fi
for a in $addrs; do
	if answers "$a"; then
		rewrite_hosts "$a $HOST $MARK"
		echo "slskd-proxy-pick: pinned $HOST to $a."
		exit 0
	fi
done
echo "slskd-proxy-pick: no address of $HOST answers on port $PORT; not pinning anything." >&2
exit 0
