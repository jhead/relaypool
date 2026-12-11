#!/bin/bash
set -euo pipefail
mac_dir="$(cd "$(dirname "$0")" && pwd)"
destination="${1:-$mac_dir/build}"
# Pin a signing identity across releases. Ad hoc signatures are only useful
# for isolated development builds because their requirement changes per build.
identity="${RELAYPOOL_SIGN_IDENTITY:-}"
if [[ -z "$identity" ]]; then
    identity="$(security find-identity -v -p codesigning | awk '/"Developer ID Application:/ {print $2}')"
    if [[ -z "$identity" || "$identity" == *$'\n'* ]]; then
        echo "Set RELAYPOOL_SIGN_IDENTITY to your signing certificate fingerprint. To create an isolated ad hoc test build, set it to -." >&2
        exit 1
    fi
fi
mkdir -p "$destination"
build_root="$(mktemp -d "${TMPDIR:-/tmp}/relaypool-mac.XXXXXXXX")"
trap 'rm -rf "$build_root"' EXIT
export CLANG_MODULE_CACHE_PATH="${CLANG_MODULE_CACHE_PATH:-$build_root/clang-cache}"
export SWIFTPM_MODULECACHE_OVERRIDE="${SWIFTPM_MODULECACHE_OVERRIDE:-$build_root/module-cache}"
export GOCACHE="${GOCACHE:-$build_root/go-cache}"
contents="$build_root/RelayPool.app/Contents"
mkdir -p "$contents/MacOS" "$contents/Helpers" "$contents/Resources"
swift build --disable-sandbox --package-path "$mac_dir" --scratch-path "$build_root/swift" -c release
swift_bin="$(swift build --disable-sandbox --package-path "$mac_dir" --scratch-path "$build_root/swift" -c release --show-bin-path)"
cp "$swift_bin/RelayPoolMenu" "$contents/MacOS/"
(cd "$mac_dir/../agent" && CGO_ENABLED=0 go build -trimpath -o "$contents/Helpers/relaypool" .)
cp "$mac_dir/Packaging/Info.plist" "$contents/Info.plist"
cp "$mac_dir/Packaging/RelayPool.icns" "$contents/Resources/"
plutil -lint "$contents/Info.plist"
sign_args=(--force --sign "$identity")
if [[ "$identity" != "-" ]]; then
    sign_args+=(--options runtime)
fi
codesign "${sign_args[@]}" --identifier app.relaypool.router "$contents/Helpers/relaypool"
codesign "${sign_args[@]}" "$build_root/RelayPool.app"
codesign --verify --strict --deep "$build_root/RelayPool.app"
ditto "$build_root/RelayPool.app" "$destination/RelayPool.app"
printf 'Built %s/RelayPool.app\n' "$destination"
