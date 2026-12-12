// APT verifies the signed index and the package digest. Version-qualified package
// URLs keep cached indices usable when a newer release becomes available.
export function aptDownload(path) {
  const file = path.slice("/apt/".length);
  const index = /^(?:relaypool\.sources|archive-key\.asc|dists\/stable\/(?:InRelease|Release(?:\.gpg)?|main\/binary-(?:amd64|arm64)\/(?:Packages(?:\.gz)?|by-hash\/SHA256\/[a-f0-9]{64})))$/;
  if (index.test(file)) {
    return "https://raw.githubusercontent.com/jhead/relaypool/refs/heads/apt-index/" + file;
  }
  const pkg = /^pool\/(\d+\.\d+\.\d+)\/(relaypool_\1-\d+_(?:amd64|arm64)\.deb)$/.exec(file);
  if (pkg) return "https://github.com/jhead/relaypool/releases/download/v" + pkg[1] + "/" + pkg[2];
  return null;
}
