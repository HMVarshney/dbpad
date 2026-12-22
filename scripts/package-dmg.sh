#!/usr/bin/env bash
# Packages build/darwin/dbpad.app into dist/dbpad-<version>.dmg (drag-to-Applications window + install notes).
#   DBPAD_SIGN_IDENTITY   also signs the .dmg (use the same Developer ID as build-app.sh)
#   DBPAD_NOTARY_PROFILE  notarizes and staples the .dmg; create the profile once, yourself, with
#                         `xcrun notarytool store-credentials <profile> --apple-id … --team-id …` (it asks for an
#                         app-specific password and keeps it in the Keychain).
set -euo pipefail
repoRoot="$(cd "$(dirname "$0")/.." && pwd)"
cd "$repoRoot"
bundlePath="build/darwin/dbpad.app"
appVersion="$(tr -d '[:space:]' < VERSION)"
[ -d "$bundlePath" ] || { echo "run scripts/build-app.sh first" >&2; exit 1; }
mkdir -p dist
diskImagePath="dist/dbpad-$appVersion.dmg"
stagingDirectory="$(mktemp -d)"
trap 'rm -rf "$stagingDirectory"' EXIT

ditto "$bundlePath" "$stagingDirectory/dbpad.app"
ln -s /Applications "$stagingDirectory/Applications"
if [ -n "${DBPAD_SIGN_IDENTITY:-}" ]; then
  cat > "$stagingDirectory/Install.txt" <<NOTES
dbpad $appVersion

Drag dbpad onto Applications, then open it from Applications.
Needs macOS 13 or later (Apple Silicon or Intel).
Dump import/export needs psql/pg_dump: brew install libpq
NOTES
else
  cat > "$stagingDirectory/Install.txt" <<NOTES
dbpad $appVersion

1. Drag dbpad onto Applications.
2. Open dbpad from Applications. macOS will say it cannot verify the app
   (it is not signed with an Apple Developer ID yet). Click Done.
3. Open System Settings > Privacy & Security, scroll down to "dbpad was blocked",
   click Open Anyway, and confirm. You only do this once.

   Or, in Terminal:  xattr -dr com.apple.quarantine /Applications/dbpad.app

Needs macOS 13 or later (Apple Silicon or Intel).
Dump import/export needs psql/pg_dump: brew install libpq
NOTES
fi

rm -f "$diskImagePath"
hdiutil create -volname "dbpad $appVersion" -srcfolder "$stagingDirectory" -fs HFS+ -format UDZO -ov "$diskImagePath" >/dev/null
if [ -n "${DBPAD_SIGN_IDENTITY:-}" ]; then
  codesign --force --timestamp --sign "$DBPAD_SIGN_IDENTITY" "$diskImagePath"
fi
if [ -n "${DBPAD_NOTARY_PROFILE:-}" ]; then
  [ -n "${DBPAD_SIGN_IDENTITY:-}" ] || { echo "notarizing needs DBPAD_SIGN_IDENTITY too" >&2; exit 1; }
  xcrun notarytool submit "$diskImagePath" --keychain-profile "$DBPAD_NOTARY_PROFILE" --wait
  xcrun stapler staple "$diskImagePath"
  spctl --assess --type open --context context:primary-signature -v "$diskImagePath"
fi
hdiutil verify "$diskImagePath" >/dev/null
echo "packaged $repoRoot/$diskImagePath ($(du -h "$diskImagePath" | cut -f1))"
