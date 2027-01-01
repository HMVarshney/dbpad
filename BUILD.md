# Building dbpad

## Prerequisites

| Tool | Version | Install |
| --- | --- | --- |
| Xcode Command Line Tools | any recent | `xcode-select --install` (full Xcode not needed) |
| Go | 1.26+ | `brew install go` |
| Node | 20+ | `brew install node@20` |
| pnpm | 10+ | `corepack enable` or `brew install pnpm` |

The Mac app is built on macOS (Wails + system WebKit, cgo). The Windows app is cross-compiled, see below.

DuckDB (S3 connections) is linked in from prebuilt libraries that `go` downloads with the other modules; it adds about
70 MB per architecture to the app. Its S3 extension (`httpfs`) is not part of that: DuckDB downloads it into
`~/Library/Application Support/dbpad/duckdb-extensions` the first time an S3 connection runs a statement. The S3 tests need it
too: without internet, run them with `DBPAD_SKIP_DUCKDB_TESTS=1`, which skips the DuckDB half.

## Build

```bash
pnpm --dir web install            # once, and after web/package.json changes
scripts/build-app.sh              # -> build/darwin/dbpad.app  (universal: Apple Silicon + Intel)
ditto build/darwin/dbpad.app ~/Applications/dbpad.app   # install locally
```

- Faster local build, one architecture: `DBPAD_ARCHS=arm64 scripts/build-app.sh`
- Version: the `VERSION` file.
- After changing dependencies: `node scripts/third-party-notices.mjs` (updates `THIRD_PARTY_NOTICES.txt`).
- App icon: newest `assets/logo/**/appicon*.png` (1024 px).

## Windows

```bash
brew install mingw-w64            # once: the C++ compiler DuckDB needs (~1.5 GB)
scripts/build-windows.sh          # -> build/windows/dbpad.exe and dbpad-<version>-windows-x64.zip
```

- 64-bit Intel/AMD only: DuckDB has no library for Windows on ARM.
- Needs the WebView2 runtime, which is part of Windows 11 and of updated Windows 10.
- Not signed: SmartScreen warns on the first start ("More info", then "Run anyway").
- Data goes to `%AppData%\dbpad`, passwords to the Windows Credential Manager.

## Package for others

```bash
scripts/package-dmg.sh            # -> dist/dbpad-<version>.dmg
```

Unsigned builds need "Open Anyway" on first launch on other Macs. To sign and notarize (needs an Apple Developer
"Developer ID Application" certificate in the Keychain and a profile from `xcrun notarytool store-credentials`):

```bash
export DBPAD_SIGN_IDENTITY="Developer ID Application: <Company> (<TEAMID>)"
scripts/build-app.sh
DBPAD_NOTARY_PROFILE=<profile> scripts/package-dmg.sh
```

## Output

| Path | What |
| --- | --- |
| `web/dist/` | UI bundle (embedded into the Go binary) |
| `build/darwin/dbpad.app` | the app, with the AI access server in `Contents/MacOS/dbpad-mcp` |
| `dist/dbpad-<version>.dmg` | the installer |
| `build/windows/dbpad-<version>-windows-x64.zip` | the Windows app |
