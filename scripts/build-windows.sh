#!/usr/bin/env bash
# Builds build/windows/dbpad.exe and dbpad-mcp.exe (64-bit Intel/AMD, Windows 10 or later) and a zip of them, on macOS or Linux.
# Needs the mingw-w64 compiler, because DuckDB is C++: brew install mingw-w64
set -euo pipefail
repoRoot="$(cd "$(dirname "$0")/.." && pwd)"
cd "$repoRoot"
toolPrefix="x86_64-w64-mingw32"
command -v "$toolPrefix-g++" >/dev/null || { echo "mingw-w64 is missing: brew install mingw-w64" >&2; exit 1; }
outputFolder="build/windows"
resourceFolder="build/windows-resources"
appVersion="$(tr -d '[:space:]' < VERSION)"
resourceObject="cmd/dbpad/resources_windows_amd64.syso" # go links every .syso of the package; never committed
trap 'rm -f "$resourceObject"' EXIT

scripts/check-changelog.sh
pnpm --dir web build
rm -rf "$outputFolder" "$resourceFolder"
mkdir -p "$outputFolder" "$resourceFolder"

# icon, version and manifest of the .exe
iconSource="$(find assets/logo -name 'appicon*.png' -type f | sort | tail -1)"
[ -n "$iconSource" ] || { echo "no appicon*.png under assets/logo" >&2; exit 1; }
iconSizes="16 32 48 64 256"
for iconSize in $iconSizes; do
  if command -v sips >/dev/null; then
    sips -z "$iconSize" "$iconSize" "$iconSource" --out "$resourceFolder/$iconSize.png" >/dev/null
  else
    convert "$iconSource" -resize "${iconSize}x${iconSize}" "$resourceFolder/$iconSize.png"
  fi
done
python3 - "$resourceFolder" $iconSizes <<'PYTHON'
import struct, sys
folder, sizes = sys.argv[1], [int(size) for size in sys.argv[2:]]
images = [open(f"{folder}/{size}.png", "rb").read() for size in sizes]
header, offset = struct.pack("<HHH", 0, 1, len(sizes)), 6 + 16 * len(sizes)
for size, image in zip(sizes, images):
    header += struct.pack("<BBBBHHII", size % 256, size % 256, 0, 0, 1, 32, len(image), offset)
    offset += len(image)
open(f"{folder}/dbpad.ico", "wb").write(header + b"".join(images))
PYTHON
cat > "$resourceFolder/dbpad.manifest" <<'MANIFEST'
<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <dependency><dependentAssembly>
    <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
  </dependentAssembly></dependency>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges>
    <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
  </requestedPrivileges></security></trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1"><application>
    <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
  </application></compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings>
    <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">permonitorv2,permonitor</dpiAwareness>
    <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
  </windowsSettings></application>
</assembly>
MANIFEST
cat > "$resourceFolder/dbpad.rc" <<RESOURCES
#include <winver.h>
3 ICON "dbpad.ico"
1 24 "dbpad.manifest"
1 VERSIONINFO
FILEVERSION ${appVersion//./,},0
PRODUCTVERSION ${appVersion//./,},0
BEGIN
  BLOCK "StringFileInfo" BEGIN BLOCK "040904b0" BEGIN
    VALUE "FileDescription", "dbpad"
    VALUE "ProductName", "dbpad"
    VALUE "CompanyName", "Avinya"
    VALUE "FileVersion", "$appVersion"
    VALUE "ProductVersion", "$appVersion"
    VALUE "OriginalFilename", "dbpad.exe"
  END END
  BLOCK "VarFileInfo" BEGIN VALUE "Translation", 0x409, 1200 END
END
RESOURCES
"$toolPrefix-windres" -I "$resourceFolder" -i "$resourceFolder/dbpad.rc" -O coff -o "$resourceObject"

CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC="$toolPrefix-gcc" CXX="$toolPrefix-g++" \
  go build -trimpath -tags production -ldflags "-s -w -H windowsgui -extldflags=-static" -o "$outputFolder/dbpad.exe" ./cmd/dbpad
# a console program (AI tools talk to it over stdin/stdout)
CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC="$toolPrefix-gcc" CXX="$toolPrefix-g++" \
  go build -trimpath -ldflags "-s -w -extldflags=-static -X main.version=$appVersion" -o "$outputFolder/dbpad-mcp.exe" ./cmd/dbpad-mcp
cp LICENSE THIRD_PARTY_NOTICES.txt "$outputFolder/"
(cd "$outputFolder" && zip -q "dbpad-$appVersion-windows-x64.zip" dbpad.exe dbpad-mcp.exe LICENSE THIRD_PARTY_NOTICES.txt)
echo "built $repoRoot/$outputFolder/dbpad-$appVersion-windows-x64.zip"
