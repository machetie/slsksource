#!/usr/bin/env bash
# Write .env for the Docker route from .env.example, with a generated slskd API key,
# slskd web password and SlskSource token, and your user and group numbers.
# Never overwrites an existing .env. Prints what it generated, never the secrets.
#
#   ./scripts/make-env.sh
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
example="$root/.env.example"
target="$root/.env"

if [ ! -f "$example" ]; then
  echo "make-env: $example not found" >&2
  exit 1
fi
if [ -e "$target" ]; then
  echo "make-env: $target already exists; nothing changed."
  exit 0
fi

# 48 hex characters (24 random bytes): letters and digits only, safe in sed and in .env.
gen() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

key="$(gen)"
web="$(gen)"
token="$(gen)"
uid="$(id -u)"
gid="$(id -g)"

# Create the file atomically with mode 600, and fail if it appeared in the meantime.
umask 077
if ! (set -o noclobber; : >"$target") 2>/dev/null; then
  echo "make-env: $target already exists; nothing changed."
  exit 0
fi
sed \
  -e "s/^SLSKD_API_KEY=.*/SLSKD_API_KEY=$key/" \
  -e "s/^SLSKD_WEB_PASSWORD=.*/SLSKD_WEB_PASSWORD=$web/" \
  -e "s/^SLSKSOURCE_TOKEN=.*/SLSKSOURCE_TOKEN=$token/" \
  -e "s/^SLSK_UID=.*/SLSK_UID=$uid/" \
  -e "s/^SLSK_GID=.*/SLSK_GID=$gid/" \
  "$example" >"$target"
chmod 600 "$target"

echo "make-env: wrote $target (mode 600)."
echo "Generated: SLSKD_API_KEY, SLSKD_WEB_PASSWORD, SLSKSOURCE_TOKEN."
echo "Set from this user: SLSK_UID=$uid, SLSK_GID=$gid."
echo "Still to fill in by hand: SOULSEEK_USERNAME and SOULSEEK_PASSWORD (your Soulseek account)."
echo "Open $target in an editor; the secrets are in that file only."
