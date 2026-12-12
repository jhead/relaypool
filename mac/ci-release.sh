#!/bin/bash
# Run on a dedicated, ephemeral macOS CI runner. Build tools never inherit
# the certificate payload, its password, or the App Store Connect private key.
set +x
set -euo pipefail
umask 077

fail() { printf 'RelayPool release: %s\n' "$*" >&2; exit 1; }
[[ $# -eq 1 || $# -eq 2 ]] || fail "usage: mac/ci-release.sh <artifact-directory> [released-app.zip]"
released_zip="${2:-}"
[[ "$(uname -s)" == Darwin ]] || fail "a macOS runner with Xcode is required"
: "${MACOS_DEVELOPER_ID_P12_BASE64:?missing Developer ID Application PKCS#12}"
: "${MACOS_DEVELOPER_ID_P12_PASSWORD:?missing PKCS#12 password}"
: "${APPLE_NOTARY_KEY_P8_BASE64:?missing App Store Connect team API private key}"
: "${APPLE_NOTARY_KEY_ID:?missing API key ID}"
: "${APPLE_NOTARY_ISSUER_ID:?missing team API issuer UUID}"
: "${APPLE_TEAM_ID:?missing Apple developer team ID}"
[[ "$APPLE_TEAM_ID" =~ ^[A-Z0-9]{10}$ ]] || fail "invalid Apple developer team ID"
[[ "$APPLE_NOTARY_KEY_ID" =~ ^[[:alnum:]]+$ ]] || fail "invalid App Store Connect key ID"
uuid_pattern='^[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}$'
[[ "$APPLE_NOTARY_ISSUER_ID" =~ $uuid_pattern ]] || fail "invalid App Store Connect team issuer UUID"

cert_data="$MACOS_DEVELOPER_ID_P12_BASE64"
cert_password="$MACOS_DEVELOPER_ID_P12_PASSWORD"
notary_data="$APPLE_NOTARY_KEY_P8_BASE64"
unset MACOS_DEVELOPER_ID_P12_BASE64 MACOS_DEVELOPER_ID_P12_PASSWORD APPLE_NOTARY_KEY_P8_BASE64

release_arch="$(uname -m)"
case "$release_arch" in arm64|x86_64) ;; *) fail "unsupported macOS architecture $release_arch" ;; esac
mac_dir="$(cd "$(dirname "$0")" && pwd)"
mkdir -p "$1"
artifacts="$(cd "$1" && pwd)"
output="$artifacts/RelayPool-macOS-$release_arch.zip"
[[ ! -e "$output" && ! -L "$output" ]] || fail "artifact already exists: $output"

scratch="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/relaypool-release.XXXXXXXX")"
keychain="$scratch/signing.keychain-db"
p12="$scratch/certificate.p12"
p8="$scratch/notary.p8"
stage_zip=""
saved_keychains=()
keychain_started=false
cleanup() {
    local result=$?
    trap - EXIT HUP INT TERM
    set +e
    if [[ "$keychain_started" == true ]]; then
        if [[ -e "$keychain" ]] && ! security delete-keychain "$keychain" >/dev/null; then
            printf 'Could not remove the temporary signing keychain.\n' >&2
            result=1
        fi
        # Bash 3.2 treats expansion of an empty array as unset under nounset.
        if ! security list-keychains -d user -s ${saved_keychains[@]+"${saved_keychains[@]}"}; then
            printf 'Could not restore the runner keychain search list.\n' >&2
            result=1
        fi
    fi
    if [[ -n "$stage_zip" ]]; then rm -f "$stage_zip"; fi
    rm -rf "$scratch"
    exit "$result"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

app="$scratch/build/RelayPool.app"
if [[ -n "$released_zip" ]]; then
    mkdir -p "$scratch/build"
    ditto -x -k "$released_zip" "$scratch/build"
else
    (umask 022; RELAYPOOL_SIGN_IDENTITY=- "$mac_dir/build-app.sh" "$scratch/build")
fi
helper="$app/Contents/Helpers/relaypool"
[[ -x "$helper" && -x "$app/Contents/MacOS/RelayPoolMenu" ]] || fail "app or router helper missing"
for executable in "$helper" "$app/Contents/MacOS/RelayPoolMenu"; do
    lipo "$executable" -verify_arch "$release_arch" || fail "missing $release_arch slice in $executable"
done

printf '%s' "$cert_data" | base64 -D > "$p12"
printf '%s' "$notary_data" | base64 -D > "$p8"
unset cert_data notary_data
openssl pkey -in "$p8" -noout -passin pass: || fail "invalid unencrypted .p8 private key"

# create-keychain can change the search list. Capture it first, preserving
# spaces in paths. All private-key operations explicitly target this keychain.
security list-keychains -d user > "$scratch/original-keychains"
while IFS= read -r entry; do
    [[ -z "$entry" ]] && continue
    if [[ "$entry" =~ ^[[:space:]]*\"([^\"]*)\"[[:space:]]*$ ]]; then
        saved_keychains+=("${BASH_REMATCH[1]}")
    else
        fail "cannot safely parse the existing user keychain search list"
    fi
done < "$scratch/original-keychains"
keychain_password="$(openssl rand -hex 32)"
keychain_started=true
security create-keychain -p "$keychain_password" "$keychain"
security list-keychains -d user -s "$keychain" ${saved_keychains[@]+"${saved_keychains[@]}"}
security set-keychain-settings -lut 7200 "$keychain"
security unlock-keychain -p "$keychain_password" "$keychain"
security import "$p12" -f pkcs12 -x -k "$keychain" -P "$cert_password" -T /usr/bin/codesign >/dev/null
rm -f "$p12"
unset cert_password
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$keychain_password" "$keychain" >/dev/null
unset keychain_password
security find-identity -v -p codesigning "$keychain" > "$scratch/identities"
identity="$(awk -v team="$APPLE_TEAM_ID" '
    length($2)==40 && $2 ~ /^[[:xdigit:]]+$/ && /"Developer ID Application: / &&
    index($0, " (" team ")\"") { print $2 }
' "$scratch/identities")"
[[ "$identity" =~ ^[[:xdigit:]]{40}$ ]] ||
    fail "expected exactly one valid Developer ID Application identity for team $APPLE_TEAM_ID in the dedicated .p12"

verify_signature() {
    local path="$1" identifier="$2" details requirement
    requirement="identifier \"$identifier\" and anchor apple generic and certificate leaf[field.1.2.840.113635.100.6.1.13] exists and certificate leaf[subject.OU] = \"$APPLE_TEAM_ID\""
    codesign --verify --strict -R="$requirement" "$path"
    details="$(codesign --display --verbose=4 "$path" 2>&1)"
    grep -Eq 'flags=0x[[:xdigit:]]+\([^)]*runtime' <<<"$details" || fail "hardened runtime missing on $identifier"
    grep -q '^Timestamp=' <<<"$details" || fail "secure timestamp missing on $identifier"
}
verify_bundle() {
    local bundle="$1"
    codesign --verify --deep --strict "$bundle"
    verify_signature "$bundle/Contents/Helpers/relaypool" app.relaypool.router
    verify_signature "$bundle" app.relaypool.menu
}
auth=(--key "$p8" --key-id "$APPLE_NOTARY_KEY_ID" --issuer "$APPLE_NOTARY_ISSUER_ID")
notarize() {
    local response notary_exit submission_id status
    response="$scratch/notary.json"
    notary_exit=0
    xcrun notarytool submit "$1" "${auth[@]}" --wait --timeout 45m --output-format json > "$response" || notary_exit=$?
    submission_id="$(plutil -extract id raw -o - "$response" 2>/dev/null || true)"
    status="$(plutil -extract status raw -o - "$response" 2>/dev/null || true)"
    if [[ $notary_exit -ne 0 || "$status" != Accepted || ! "$submission_id" =~ $uuid_pattern ]]; then
        printf 'Notarization did not complete successfully (status %s, submission %s).\n' "${status:-unknown}" "${submission_id:-unknown}" >&2
        if [[ "$submission_id" =~ $uuid_pattern ]]; then
            xcrun notarytool log "$submission_id" "${auth[@]}" >&2 || true
        fi
        exit 1
    fi
    printf 'Apple accepted notarization submission %s.\n' "$submission_id"
}
if [[ -z "$released_zip" ]]; then
    sign=(--force --sign "$identity" --keychain "$keychain" --options runtime --timestamp)
    codesign "${sign[@]}" --identifier app.relaypool.router "$helper"
    codesign "${sign[@]}" "$app"
    verify_bundle "$app"
    ditto -c -k --sequesterRsrc --keepParent "$app" "$scratch/submit.zip"
    notarize "$scratch/submit.zip"
    xcrun stapler staple "$app"
fi
verify_bundle "$app"
xcrun stapler validate "$app"
spctl --assess --type execute --verbose=4 "$app"

# Finder uses the source folder's mode for the root of the mounted volume.
image_root="$scratch/image"
mkdir -m 0755 "$image_root"
ditto "$app" "$image_root/RelayPool.app"
ln -s /Applications "$image_root/Applications"
dmg="$scratch/RelayPool-macOS-$release_arch.dmg"
hdiutil create -volname RelayPool -fs HFS+ -format UDZO -srcfolder "$image_root" "$dmg"
codesign --sign "$identity" --keychain "$keychain" --timestamp --identifier app.relaypool.menu.diskimage "$dmg"
notarize "$dmg"
rm -f "$p8"
xcrun stapler staple "$dmg"
codesign --verify --strict "$dmg"
xcrun stapler validate "$dmg"
spctl --assess --type open --context context:primary-signature --verbose=4 "$dmg"
hdiutil verify "$dmg"
chmod 0644 "$dmg"
dmg_output="$artifacts/$(basename "$dmg")"
[[ ! -e "$dmg_output" && ! -L "$dmg_output" ]] || fail "artifact already exists: $dmg_output"
stage_zip="$(mktemp "$artifacts/.relaypool-image.XXXXXXXX")"
cp -p "$dmg" "$stage_zip"
ln "$stage_zip" "$dmg_output"
rm -f "$stage_zip"
stage_zip=""
if [[ -n "$released_zip" ]]; then exit 0; fi

# Check the actual archive our release job will distribute, including its ticket.
stage_zip="$(mktemp "$artifacts/.relaypool-archive.XXXXXXXX")"
ditto -c -k --sequesterRsrc --keepParent "$app" "$stage_zip"
mkdir "$scratch/unpacked"
ditto -x -k "$stage_zip" "$scratch/unpacked"
unpacked="$scratch/unpacked/RelayPool.app"
verify_bundle "$unpacked"
xcrun stapler validate "$unpacked"
spctl --assess --type execute --verbose=4 "$unpacked"
chmod 0644 "$stage_zip"
# Same-directory hard link publishes atomically and refuses an existing name.
ln "$stage_zip" "$output"
printf 'Verified notarized archive: %s\n' "$output"
