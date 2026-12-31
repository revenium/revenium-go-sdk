#!/usr/bin/env bash
set -euo pipefail

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  exit 1
}

[ $# -eq 2 ] || {
  printf 'Usage: %s <version> <commit sha>\n' "$0" >&2
  exit 2
}

version="${1#v}"
sha="$2"
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "version $version is not X.Y.Z"
[ "$(git rev-parse HEAD)" = "$(git rev-parse --verify --quiet "${sha}^{commit}")" ] ||
  fail "the checkout is not commit $sha, so its module list is not the scanned one"

modules="$("$script_dir/release-modules.sh" "$(git rev-parse --show-toplevel)")"
remote_tags="$(git ls-remote --tags origin)"

tags=()
for module in $modules; do
  tags+=("${module}/v${version}")
done
tags+=("v${version}")

existing=""
for tag in "${tags[@]}"; do
  if git rev-parse -q --verify "refs/tags/${tag}" >/dev/null ||
    [[ $'\n'"${remote_tags}"$'\n' == *$'\t'"refs/tags/${tag}"$'\n'* ]]; then
    existing="${existing} ${tag}"
  fi
done
[ -z "$existing" ] || fail "these tags already exist, so nothing was tagged:${existing}"

refs=()
for tag in "${tags[@]}"; do
  case "$tag" in
    v*) message="Release v${version}" ;;
    *) message="${tag%%/*}: release v${version}" ;;
  esac
  git tag -a "$tag" -m "$message" "$sha"
  refs+=("refs/tags/${tag}")
done

git push --atomic origin "${refs[@]}"

printf 'Tagged %s modules and the repository root at %s as v%s\n' "$((${#tags[@]} - 1))" "$sha" "$version"
