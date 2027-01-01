#!/usr/bin/env bash
# Builds build/darwin/dbpad.app: UI build, universal Go binaries (Apple Silicon + Intel; dbpad and dbpad-mcp, the program
# AI tools start), icon, Info.plist, signature.
#   DBPAD_ARCHS="arm64"          build only these architectures (default "arm64 amd64" = universal)
#   DBPAD_SIGN_IDENTITY="Developer ID Application: …"   sign for distribution (hardened runtime);
#                                without it the app is ad-hoc signed and only opens on other Macs via "Open Anyway".
set -euo pipefail
repoRoot="$(cd "$(dirname "$0")/.." && pwd)"
cd "$repoRoot"
bundlePath="build/darwin/dbpad.app"
appVersion="$(tr -d '[:space:]' < VERSION)"
buildArchitectures="${DBPAD_ARCHS:-arm64 amd64}"

scripts/check-changelog.sh
pnpm --dir web build
rm -rf "$bundlePath"
mkdir -p "$bundlePath/Contents/MacOS" "$bundlePath/Contents/Resources"
architectureBinaries=()
mcpArchitectureBinaries=()
for goArchitecture in $buildArchitectures; do
  case "$goArchitecture" in
    arm64) clangArchitecture=arm64 ;;
    amd64) clangArchitecture=x86_64 ;;
    *) echo "unknown architecture $goArchitecture" >&2; exit 1 ;;
  esac
  architectureBinary="build/darwin/dbpad-$goArchitecture"
  MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0" \
    CGO_ENABLED=1 GOOS=darwin GOARCH="$goArchitecture" CC="clang -arch $clangArchitecture" \
    go build -trimpath -ldflags "-s -w" -o "$architectureBinary" ./cmd/dbpad 2> >(grep -v "ld: warning" >&2)
  architectureBinaries+=("$architectureBinary")
  mcpArchitectureBinary="build/darwin/dbpad-mcp-$goArchitecture"
  MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0" \
    CGO_ENABLED=1 GOOS=darwin GOARCH="$goArchitecture" CC="clang -arch $clangArchitecture" \
    go build -trimpath -ldflags "-s -w -X main.version=$appVersion" -o "$mcpArchitectureBinary" ./cmd/dbpad-mcp 2> >(grep -v "ld: warning" >&2)
  mcpArchitectureBinaries+=("$mcpArchitectureBinary")
done
lipo -create "${architectureBinaries[@]}" -output "$bundlePath/Contents/MacOS/dbpad"
mcpPath="$bundlePath/Contents/MacOS/dbpad-mcp"
lipo -create "${mcpArchitectureBinaries[@]}" -output "$mcpPath"
rm -f "${architectureBinaries[@]}" "${mcpArchitectureBinaries[@]}"
echo "architectures: dbpad $(lipo -archs "$bundlePath/Contents/MacOS/dbpad"), dbpad-mcp $(lipo -archs "$mcpPath")"

# App icon: assets/logo/appicon.png is full-bleed 1024 px; macOS icons sit inside an 824 px grid with a
# transparent margin, so scale it down and pad it before building the .icns (otherwise it looks oversized).
iconWorkDir="build/icon"
rm -rf "$iconWorkDir" && mkdir -p "$iconWorkDir/dbpad.iconset"
# the newest appicon*.png anywhere under assets/logo (the logo gets renamed or moved into a subfolder)
iconSource="$(find assets/logo -name 'appicon*.png' -type f -exec stat -f '%m %N' {} + 2>/dev/null | sort -rn | head -1 | cut -d' ' -f2-)"
[ -n "$iconSource" ] || { echo "no appicon*.png under assets/logo" >&2; exit 1; }
echo "app icon: $iconSource"
sips -Z 824 "$iconSource" --out "$iconWorkDir/scaled.png" >/dev/null
sips --padToHeightWidth 1024 1024 "$iconWorkDir/scaled.png" --out "$iconWorkDir/padded.png" >/dev/null
for iconSize in 16 32 128 256 512; do
  sips -z "$iconSize" "$iconSize" "$iconWorkDir/padded.png" --out "$iconWorkDir/dbpad.iconset/icon_${iconSize}x${iconSize}.png" >/dev/null
  doubleSize=$((iconSize * 2))
  sips -z "$doubleSize" "$doubleSize" "$iconWorkDir/padded.png" --out "$iconWorkDir/dbpad.iconset/icon_${iconSize}x${iconSize}@2x.png" >/dev/null
done
iconutil -c icns "$iconWorkDir/dbpad.iconset" -o "$bundlePath/Contents/Resources/dbpad.icns"

# the licences of the bundled libraries and fonts must travel with the app
cp LICENSE THIRD_PARTY_NOTICES.txt "$bundlePath/Contents/Resources/"

cat > "$bundlePath/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key><string>dbpad</string>
	<key>CFBundleDisplayName</key><string>dbpad</string>
	<key>CFBundleIdentifier</key><string>tech.avinya.dbpad</string>
	<key>CFBundleExecutable</key><string>dbpad</string>
	<key>CFBundleIconFile</key><string>dbpad</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleVersion</key><string>$appVersion</string>
	<key>CFBundleShortVersionString</key><string>$appVersion</string>
	<key>LSMinimumSystemVersion</key><string>13.0</string>
	<key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
PLIST

# dbpad-mcp is signed first: signing the bundle seals the signatures of the programs inside it
if [ -n "${DBPAD_SIGN_IDENTITY:-}" ]; then
  for signedPath in "$mcpPath" "$bundlePath"; do
    codesign --force --options runtime --timestamp --entitlements scripts/macos/entitlements.plist \
      --sign "$DBPAD_SIGN_IDENTITY" "$signedPath"
  done
  echo "signed with: $DBPAD_SIGN_IDENTITY"
else
  codesign --force --sign - "$mcpPath"
  codesign --force --sign - "$bundlePath"
  echo "ad-hoc signed (set DBPAD_SIGN_IDENTITY to sign for distribution)"
fi
codesign --verify --strict "$mcpPath"
codesign --verify --strict "$bundlePath"
echo "built $repoRoot/$bundlePath ($appVersion)"
