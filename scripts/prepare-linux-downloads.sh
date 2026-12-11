#!/bin/sh
# Stage only redistributable Linux release archives and their HTTPS bootstrap.
set -eu
if [ "$#" != 1 ]; then echo "Usage: $0 RELEASE_ARCHIVE_DIRECTORY" >&2; exit 2; fi
scripts=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
dest="$scripts/../cloud/linux-downloads"
for arch in amd64 arm64; do
    archive="RelayPool-linux-$arch.tar.gz"
    file="$1/$archive"
    sha=$(shasum -a 256 "$file" | cut -d ' ' -f 1)
    [ "${#sha}" -eq 64 ] || { echo "Missing digest for $file" >&2; exit 1; }
    mkdir -p "$dest/releases/linux/$sha"
    cp "$file" "$dest/releases/linux/$sha/$archive"
    case "$arch" in amd64) amd_hash=$sha ;; arm64) arm_hash=$sha ;; esac
done
sed -e "s/@AMD64_SHA@/$amd_hash/g" -e "s/@ARM64_SHA@/$arm_hash/g" "$scripts/install-from-web.sh.in" > "$dest/install.sh"
cat > "$dest/_headers" <<'HEADERS'
/install.sh
  Cache-Control: no-store
  Content-Type: text/plain; charset=utf-8
  X-Content-Type-Options: nosniff
/releases/linux/*
  Cache-Control: public, max-age=31536000, immutable
HEADERS
