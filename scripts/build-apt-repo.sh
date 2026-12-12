#!/usr/bin/env bash
# Run on Ubuntu with apt-utils, dpkg-dev and an isolated signing keyring.
set -euo pipefail
if [[ $# != 3 ]]; then echo "usage: $0 VERSION RELEASE_DOWNLOAD_DIR INDEX_DIR" >&2; exit 2; fi
version=$1
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
: "${SOURCE_DATE_EPOCH:?set to the stable release publication time}"
downloads=$(realpath "$2")
index=$(realpath "$3")
project=$(cd "$(dirname "$0")/.." && pwd)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
pkgver="$version-1"
public_key="$project/packaging/apt/archive-key.asc"
fingerprint=$(gpg --show-keys --with-colons "$public_key" | awk -F: '$1=="fpr" && !seen++ {print $10}')
[[ -n "$fingerprint" ]]

# Only immutable .deb files go to GitHub Releases. Git stores the signed metadata.
cd "$scratch"
pool="pool/$version"
mkdir -p "$pool"
release="$index/dists/stable"
mkdir -p "$release"
for arch in amd64 arm64; do
    src="RelayPool-linux-$arch"
    tar -xzf "$downloads/$src.tar.gz" "$src/relaypool" "$src/README.md" "$src/relaypool.service"
    root="$scratch/pkg-$arch"
    install -Dm755 "$src/relaypool" "$root/usr/bin/relaypool"
    unit="$root/usr/lib/systemd/user/relaypool.service"
    install -Dm644 "$src/relaypool.service" "$unit"
    sed -i 's|^ExecStart=%h/.local/bin/relaypool serve$|ExecStart=/usr/bin/relaypool serve|' "$unit"
    grep -Fxq 'ExecStart=/usr/bin/relaypool serve' "$unit"
    install -Dm644 "$src/README.md" "$root/usr/share/doc/relaypool/README.md"
    mkdir "$root/DEBIAN"
    cat > "$root/DEBIAN/control" <<CONTROL
Package: relaypool
Version: $pkgver
Architecture: $arch
Section: net
Priority: optional
Maintainer: RelayPool <packages@jxh.io>
Depends: ca-certificates
Homepage: https://github.com/jhead/relaypool
Description: Local inference router for shared model backends
 Includes the RelayPool CLI and a systemd user service.
CONTROL
    deb="relaypool_${pkgver}_${arch}.deb"
    dpkg-deb --root-owner-group -Zxz --build "$root" "$pool/$deb"
    cp "$pool/$deb" "$downloads/$deb"
    binary="$release/main/binary-$arch"
    mkdir -p "$binary/by-hash/SHA256"
    dpkg-scanpackages --arch "$arch" "$pool" /dev/null > "$binary/Packages"
    gzip -n -c "$binary/Packages" > "$binary/Packages.gz"
    for file in "$binary/Packages" "$binary/Packages.gz"; do
        cp "$file" "$binary/by-hash/SHA256/$(sha256sum "$file" | cut -d' ' -f1)"
    done
done
# Generate from a clean tree so old signatures and retained by-hash files never enter Release.
mkdir -p metadata/main
for arch in amd64 arm64; do
    mkdir "metadata/main/binary-$arch"
    cp "$release/main/binary-$arch"/Packages{,.gz} "metadata/main/binary-$arch/"
done
apt-ftparchive -o APT::FTPArchive::Release::Origin=RelayPool \
    -o APT::FTPArchive::Release::Label=RelayPool -o APT::FTPArchive::Release::Suite=stable \
    -o APT::FTPArchive::Release::Codename=stable -o 'APT::FTPArchive::Release::Architectures=amd64 arm64' \
    -o APT::FTPArchive::Release::Components=main -o APT::FTPArchive::Release::Acquire-By-Hash=yes \
    -o APT::FTPArchive::Release::SHA512=false release metadata > "$release/Release"
gpg --batch --yes --local-user "$fingerprint" --digest-algo SHA256 --clearsign -o "$release/InRelease" "$release/Release"
gpg --batch --yes --local-user "$fingerprint" --digest-algo SHA256 --armor --detach-sign -o "$release/Release.gpg" "$release/Release"
gpg --batch --dearmor -o "$scratch/check.gpg" "$public_key"
gpgv --keyring "$scratch/check.gpg" "$release/InRelease"
install -m644 "$public_key" "$index/archive-key.asc"
cat > "$index/relaypool.sources" <<'SOURCE'
Types: deb
URIs: https://relaypool.jxh.io/apt
Suites: stable
Components: main
Architectures: amd64 arm64
Signed-By:
SOURCE
sed -e 's/^$/./' -e 's/^/ /' "$public_key" >> "$index/relaypool.sources"
