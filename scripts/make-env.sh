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
# shellcheck source=lib.sh
. "$root/scripts/lib.sh"

if [ ! -f "$example" ] || [ ! -r "$example" ]; then
  echo "make-env: $example not found or not readable" >&2
  exit 1
fi
if [ -e "$target" ]; then
  echo "make-env: $target already exists; nothing changed."
  exit 0
fi

key="$(gen)"
web="$(gen)"
token="$(gen)"
uid="$(id -u)"
gid="$(id -g)"

# Build the file under a temporary name in the same directory (mode 600 before any secret is
# written), and move it to .env only when everything worked. A failed run leaves no .env.
umask 077
tmp="$(mktemp "$root/.env.tmp.XXXXXX")"
trap 'rm -f "$tmp"' EXIT
chmod 600 "$tmp"

keys=(SLSKD_API_KEY SLSKD_WEB_PASSWORD SLSKSOURCE_TOKEN SLSK_UID SLSK_GID)
vals=("$key" "$web" "$token" "$uid" "$gid")
sedargs=(-e "")
appended=()
for i in "${!keys[@]}"; do
  if grep -q "^${keys[$i]}=" "$example"; then
    sedargs+=(-e "s/^${keys[$i]}=.*/${keys[$i]}=${vals[$i]}/")
  else
    appended+=("$i")
  fi
done
sed "${sedargs[@]}" "$example" >"$tmp"
for i in ${appended[@]+"${appended[@]}"}; do
  printf '%s=%s\n' "${keys[$i]}" "${vals[$i]}" >>"$tmp"
done

# Final step that cannot overwrite: a hard link fails if .env appeared in the meantime.
# Without hard links (some filesystems), create .env exclusively (noclobber = O_EXCL, mode 600
# from the umask) and copy into it; an existing .env is never touched.
if ! lnerr="$(ln "$tmp" "$target" 2>&1)"; then
  if [ -e "$target" ]; then
    echo "make-env: $target already exists; nothing changed."
    exit 0
  fi
  if ! mverr="$( (set -o noclobber; : >"$target") 2>&1)"; then
    if [ -e "$target" ]; then
      echo "make-env: $target already exists; nothing changed."
      exit 0
    fi
    echo "make-env: could not create $target (hard link: $lnerr; exclusive create: $mverr)" >&2
    exit 1
  fi
  if ! cat "$tmp" >"$target"; then
    rm -f "$target"
    echo "make-env: could not write $target (hard link: $lnerr)" >&2
    exit 1
  fi
fi

echo "make-env: wrote $target (mode 600)."
echo "Generated: SLSKD_API_KEY, SLSKD_WEB_PASSWORD, SLSKSOURCE_TOKEN."
echo "Set from this user: SLSK_UID=$uid, SLSK_GID=$gid."
if [ "${#appended[@]}" -gt 0 ]; then
  names=""
  for i in ${appended[@]+"${appended[@]}"}; do names="$names ${keys[$i]}"; done
  echo "Not in .env.example, so appended at the end:$names."
fi
if [ -n "${SLSK_FROM_INSTALLER:-}" ]; then
  echo "SOULSEEK_USERNAME and SOULSEEK_PASSWORD are set by the installer from your answers; the secrets are in $target only."
else
  echo "Still to fill in by hand: SOULSEEK_USERNAME and SOULSEEK_PASSWORD (your Soulseek account)."
  echo "Open $target in an editor; the secrets are in that file only."
fi
