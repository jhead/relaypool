# Publishing RelayPool

Tagged versions publish to [GitHub Releases](https://github.com/jhead/relaypool/releases). Each release includes the signed and notarized Apple Silicon application, Linux binaries for AMD64 and ARM64, and a SHA-256 manifest.

## Configure Apple signing

In repository **Settings → Environments**, create the `release` environment. Add these environment secrets to give the hosted macOS signing job access to the publishing team's identity. The workflow uses a team App Store Connect API key for notarization. [GitHub environment setup](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments)

| Environment secret | Value |
| --- | --- |
| `MACOS_DEVELOPER_ID_P12_BASE64` | Base64 of the binary PKCS#12 export containing the **Developer ID Application** certificate and its private key |
| `MACOS_DEVELOPER_ID_P12_PASSWORD` | Password used when exporting that PKCS#12 |
| `APPLE_NOTARY_KEY_P8_BASE64` | Base64 of the complete private `.p8` file for the team App Store Connect API key |
| `APPLE_NOTARY_KEY_ID` | The API key's Key ID |
| `APPLE_NOTARY_ISSUER_ID` | Issuer ID of the App Store Connect team key |
| `APPLE_TEAM_ID` | Apple Developer Team ID that owns the Developer ID Application certificate |

To transfer the two file-based secrets directly from a machine that holds the credentials, enter the private file paths in these commands. The GitHub CLI accepts the encoded contents through standard input. Set the other four values in the environment's settings or use the interactive `gh secret set` prompt. [GitHub Actions secrets](https://docs.github.com/en/actions/how-tos/write-workflows/choose-what-workflows-do/use-secrets)

```sh
openssl base64 -A -in /path/to/DeveloperID.p12 | gh secret set MACOS_DEVELOPER_ID_P12_BASE64 --env release --repo jhead/relaypool
openssl base64 -A -in /path/to/AuthKey.p8 | gh secret set APPLE_NOTARY_KEY_P8_BASE64 --env release --repo jhead/relaypool
gh secret list --env release --repo jhead/relaypool
```

Linux builds use Go on the hosted Ubuntu runner. GitHub issues the publishing job's `GITHUB_TOKEN` with release-write permission. The Apple signing job requires all six environment secrets.

## Tag a release

1. Update `CFBundleShortVersionString` in `mac/Packaging/Info.plist` to the release version in `X.Y.Z` format. Commit the release changes and merge them into `main`.
2. On the release commit, create and push the matching `vX.Y.Z` tag. The commands below read the release version from the committed plist.

   ```sh
   version=$(git show HEAD:mac/Packaging/Info.plist | python3 -c 'import plistlib,sys; print(plistlib.loads(sys.stdin.buffer.read())["CFBundleShortVersionString"])')
   git tag -a "v$version" -m "RelayPool $version"
   git push origin "v$version"
   ```

3. Follow **Actions → Release**. The tag workflow validates the version, runs CI, builds both Linux archives and builds, signs and notarizes the macOS app. It checks the stapled application before publishing the archives and their checksums on GitHub. A signing or notarization failure stops publication. [Release workflow](.github/workflows/release.yml)

| Release asset | Contents |
| --- | --- |
| `RelayPool-macOS-arm64.dmg` | Signed and notarized Apple Silicon disk image with an Applications shortcut |
| `RelayPool-macOS-arm64.zip` | `RelayPool.app` for Apple Silicon |
| `RelayPool-linux-amd64.tar.gz` | Linux CLI, installer, systemd service and router guide for x86-64, including WSL |
| `RelayPool-linux-arm64.tar.gz` | The same Linux bundle for ARM64 |
| `SHA256SUMS` | SHA-256 digests for the four downloads |

With all five files in one directory, run `shasum -a 256 -c SHA256SUMS` on macOS or `sha256sum -c SHA256SUMS` on Linux to verify the downloads.

## Update the hosted Linux installer

The public WSL command downloads its installer from `relaypool.jxh.io`. Updating that installer is a separate Cloudflare deployment. Download both Linux archives from the chosen GitHub release and compare their hashes to its `SHA256SUMS`. Run `./scripts/prepare-linux-downloads.sh /path/to/archives` in this checkout. The script stages content-addressed archives and embeds their expected checksums in the bootstrap script. Apply pending D1 migrations and deploy the Worker using the operator's private Wrangler configuration. [Cloudflare deployment guide](cloud/README.md)

## Signed APT repository

After a tagged GitHub release succeeds, the APT workflow verifies both published Linux archives, packages the router at `/usr/bin/relaypool` with a systemd user unit, and attaches the two versioned Debian packages to the release. It then signs and pushes the stable repository metadata to the `apt-index` branch. The Cloudflare Worker serves the entry point at `https://relaypool.jxh.io/apt`. APT authenticates downloads with the repository-specific public key embedded in `relaypool.sources`. The signing fingerprint is `5A27 131C A5BE 2F27 4991 AFCD 60BF C59A 7165 8707`.

For a retry or an existing release, run the **Publish APT repository** workflow on `main`. It selects the latest published stable release and verifies any existing packages before advertising them. The dedicated secret `APT_ARCHIVE_KEY` lives in the main-only `apt-publish` environment. [APT workflow](.github/workflows/apt.yml)

## Build and test

| Component | From the source directory |
| --- | --- |
| macOS app | `./mac/build-app.sh ./dist` on a Mac with Swift and Go |
| Native CLI | `cd agent && go build -o relaypool .` |
| Both Linux bundles | `./scripts/package-linux.sh ./dist` |
| Router tests | `cd agent && go test -race ./...` |
| Cloud tests | `cd cloud && npm ci && npm test` |
| Mac tests | `cd mac && swift test` |
| Two-device smoke test | Install the locked cloud dependencies, then run `node scripts/smoke.mjs` from this directory |

The smoke test starts local Go routers and a local Worker with D1. It uses temporary device identities, a simulated identity provider, and test model servers. It covers enrollment, team isolation, concurrent routing, streaming, analytics, offline resources, and failover. See the [Mac build guide](mac/README.md#build-locally) for signing a local app.
