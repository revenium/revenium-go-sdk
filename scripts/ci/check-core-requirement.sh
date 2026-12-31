#!/usr/bin/env bash
set -euo pipefail

# Consumers ignore the replace directive that points every provider at ../core,
# so a provider module tagged while still requiring an older core builds against
# that older core and misses whatever the release added to it.

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="${1:-$(cd "$script_dir/../.." && pwd)}"
core_module="github.com/revenium/revenium-go-sdk/core"
failures=0

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

core_requirement() {
  awk -v core="$core_module" '
    /^replace/ { next }
    $1 == "require" && $2 == core { print $3; exit }
    $1 == core { print $2; exit }
  ' "$1"
}

version="${CORE_RELEASE_VERSION:-$("$script_dir/changelog-version.sh" "$root")}"
version="${version#v}"
[ -n "$version" ] || {
  printf 'FAIL: no release heading such as "## [1.2.3]" found in %s/CHANGELOG.md\n' "$root" >&2
  exit 1
}

modules="$("$script_dir/release-modules.sh" "$root")"
checked=0
for module in $modules; do
  [ "$module" != core ] || continue
  required="$(core_requirement "$root/$module/go.mod")"
  [ -n "$required" ] || continue
  checked=$((checked + 1))
  [ "$required" = "v$version" ] ||
    fail "$module/go.mod requires $core_module $required, but this release is v$version; raise the require line to v$version"
done

[ "$checked" -gt 0 ] || fail "no provider go.mod under $root requires $core_module"

if [ "$failures" -gt 0 ]; then
  exit 1
fi
printf 'Every provider module requires core v%s (%d modules)\n' "$version" "$checked"
