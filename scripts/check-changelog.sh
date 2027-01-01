#!/usr/bin/env bash
# Fails when CHANGELOG.md has no section, or an empty one, for the version in VERSION. The build scripts run it first.
set -euo pipefail
cd "$(dirname "$0")/.."
appVersion="$(tr -d '[:space:]' < VERSION)"
entryCount="$(awk -v heading="## $appVersion" '
  /^## / { inSection = ($0 == heading || index($0, heading " ") == 1); next }
  inSection && /^- / { entries++ }
  END { print entries + 0 }' CHANGELOG.md)"
if [ "$entryCount" -eq 0 ]; then
  echo "CHANGELOG.md has no entries for $appVersion: add a \"## $appVersion - $(date +%Y-%m-%d)\" section" >&2
  exit 1
fi
