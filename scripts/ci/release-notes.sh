#!/usr/bin/env bash
set -euo pipefail

[ $# -ge 1 ] || {
  printf 'Usage: %s <version> [root]\n' "$0" >&2
  exit 2
}

version="${1#v}"
root="${2:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}"

notes="$(awk -v heading="## [${version}]" '
  index($0, heading) == 1 { found = 1; next }
  /^## \[/ { if (found) exit }
  found { print }
' "$root/CHANGELOG.md")"

[ -n "$(printf '%s' "$notes" | tr -d '[:space:]')" ] || {
  printf 'FAIL: %s/CHANGELOG.md has no "## [%s]" section with release notes\n' "$root" "$version" >&2
  exit 1
}

printf '%s\n' "$notes"
