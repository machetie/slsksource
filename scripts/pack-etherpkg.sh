#!/usr/bin/env bash
# Builds dist/community.slsksource-<version>.etherpkg from the plugin's manifest files.
# Used by CI (ci.yml, job etherpkg) and by the release workflow, so both pack the same way.
#
#   scripts/pack-etherpkg.sh                       download the stock Ether CLI, check it, pack
#   ETHER_CLI=/path/to/ether scripts/pack-etherpkg.sh   use a CLI you already have (no download)
#   OUT_DIR=somewhere scripts/pack-etherpkg.sh     write there instead of dist/
#
# Only "ether plugin check" and "ether plugin pack" are ever run: any other argument starts a full server.
set -euo pipefail

ETHER_VERSION=0.3.32
ETHER_TARBALL="ether_${ETHER_VERSION}_linux_amd64.tar.gz"
ETHER_BASE="https://github.com/braedonsaunders/ether/releases/download/v${ETHER_VERSION}"
# sha256 of that tarball, pinned here as well as checked against the release's checksums.txt.
ETHER_SHA256=79ba89c4479c22a2b529e3561b339886a049f652007901a3e85cd4abd1feda98

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
SRC="$ROOT/cmd/slsksource"
OUT_DIR=${OUT_DIR:-$ROOT/dist}
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

if [ -z "${ETHER_CLI:-}" ]; then
	curl -fsSL --retry 3 -o "$WORK/$ETHER_TARBALL" "$ETHER_BASE/$ETHER_TARBALL"
	curl -fsSL --retry 3 -o "$WORK/checksums.txt" "$ETHER_BASE/checksums.txt"
	got=$(sha256sum "$WORK/$ETHER_TARBALL" | cut -d' ' -f1)
	listed=$(awk -v f="$ETHER_TARBALL" '$2 == f { print $1 }' "$WORK/checksums.txt")
	[ -n "$listed" ] || die "checksums.txt of the Ether release does not list $ETHER_TARBALL"
	[ "$got" = "$listed" ] || die "the downloaded $ETHER_TARBALL ($got) does not match the release's checksums.txt ($listed)"
	[ "$got" = "$ETHER_SHA256" ] || die "the downloaded $ETHER_TARBALL ($got) does not match the sha256 pinned in this script ($ETHER_SHA256)"
	mkdir "$WORK/cli"
	tar -xzf "$WORK/$ETHER_TARBALL" -C "$WORK/cli"
	ETHER_CLI=$(find "$WORK/cli" -type f -name ether | head -n 1)
	[ -n "$ETHER_CLI" ] || die "no 'ether' program inside $ETHER_TARBALL"
	chmod +x "$ETHER_CLI"
fi
[ -x "$ETHER_CLI" ] || die "ETHER_CLI is not an executable file: $ETHER_CLI"

VERSION=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' "$SRC/manifest.json")
ID=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "$SRC/manifest.json")

# Stage only what a package holds: the manifest files, no Go source.
STAGE="$WORK/stage"
mkdir "$STAGE"
cp "$SRC/manifest.json" "$SRC/settings.schema.json" "$STAGE/"
cp -r "$SRC/i18n" "$SRC/assets" "$STAGE/"
if find "$STAGE" -name '*.go' | grep -q .; then die "Go files in the staging folder"; fi

mkdir -p "$OUT_DIR"
OUT="$OUT_DIR/$ID-$VERSION.etherpkg"
rm -f "$OUT"
"$ETHER_CLI" plugin check "$STAGE"
"$ETHER_CLI" plugin pack -o "$OUT" "$STAGE"
[ -s "$OUT" ] || die "no package was written to $OUT"

# List the archive; a package with source files in it is a failed build.
python3 -I - "$OUT" <<'PY'
import sys, zipfile
names = zipfile.ZipFile(sys.argv[1]).namelist()
print("\n".join(names))
bad = [n for n in names if n.endswith(".go")]
if bad:
    sys.exit("ERROR: the package holds Go files: " + ", ".join(bad))
PY
sha256sum "$OUT"
