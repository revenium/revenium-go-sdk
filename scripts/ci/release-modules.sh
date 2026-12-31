#!/usr/bin/env bash
set -euo pipefail

root="${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}"

[ -f "$root/core/go.mod" ] || {
  printf 'FAIL: no core/go.mod under %s\n' "$root" >&2
  exit 1
}

printf 'core\n'
for gomod in "$root"/*/go.mod; do
  module="$(basename "$(dirname "$gomod")")"
  case "$module" in core | examples) continue ;; esac
  printf '%s\n' "$module"
done
