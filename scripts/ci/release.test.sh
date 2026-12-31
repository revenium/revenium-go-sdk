#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

export GIT_AUTHOR_NAME=release-test GIT_AUTHOR_EMAIL=release-test@example.invalid
export GIT_COMMITTER_NAME=release-test GIT_COMMITTER_EMAIL=release-test@example.invalid

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  exit 1
}

expect_failure() {
  local name="$1" message="$2"
  shift 2
  if "$@" >"$work/$name.out" 2>&1; then
    fail "$name: expected a failure"
  fi
  grep -Fq -- "$message" "$work/$name.out" ||
    fail "$name: expected '$message' in: $(cat "$work/$name.out")"
}

sha256_of() {
  sha256sum "$1" | cut -d' ' -f1
}

write_report() {
  local report="$1" verdict="$2"
  shift 2
  printf '%s\n' "$@" | jq -R . | jq -s --arg verdict "$verdict" '{verdict: $verdict, files: map({path: "archive", sha256: .})}' >"$report"
}

test_release_modules() {
  local tree="$work/modules" module
  for module in openai core webhooks examples; do
    mkdir -p "$tree/$module"
    touch "$tree/$module/go.mod"
  done
  mkdir -p "$tree/scripts/tool" "$tree/docs"
  touch "$tree/scripts/tool/go.mod"

  [ "$("$script_dir/release-modules.sh" "$tree")" = "$(printf '%s\n' core openai webhooks)" ] ||
    fail "release-modules: expected core first, then openai and webhooks, without examples, scripts or docs"

  mkdir -p "$work/no-core/openai"
  touch "$work/no-core/openai/go.mod"
  expect_failure release-modules-no-core "no core/go.mod under" "$script_dir/release-modules.sh" "$work/no-core"
}

write_changelog_fixture() {
  mkdir -p "$1"
  cat >"$1/CHANGELOG.md" <<'CHANGELOG'
# Changelog

## [Unreleased]

- Pending

## [2.1.0] - 2027-02-01

## [2.0.0] - 2027-01-01

### Fixed

- Second

## [1.0.0] - 2026-01-01

- First
CHANGELOG
}

test_changelog_version() {
  write_changelog_fixture "$work/changelog-version"
  [ "$("$script_dir/changelog-version.sh" "$work/changelog-version")" = 2.1.0 ] ||
    fail "changelog-version: expected 2.1.0, the newest released heading after Unreleased"
}

test_release_notes() {
  local notes="$work/release-notes"
  write_changelog_fixture "$notes"

  [ "$("$script_dir/release-notes.sh" v2.0.0 "$notes")" = $'\n### Fixed\n\n- Second' ] ||
    fail "release-notes: the 2.0.0 notes are not its Fixed section alone"
  [ "$("$script_dir/release-notes.sh" 1.0.0 "$notes" | tr -d '\n')" = '- First' ] ||
    fail "release-notes: the 1.0.0 notes are not '- First'"
  expect_failure release-notes-empty 'has no "## [2.1.0]" section' "$script_dir/release-notes.sh" 2.1.0 "$notes"
  expect_failure release-notes-missing 'has no "## [9.9.9]" section' "$script_dir/release-notes.sh" 9.9.9 "$notes"
}

test_require_scanned_archive() {
  local checker="$script_dir/require-scanned-archive.sh" dir="$work/scanned" sha
  mkdir -p "$dir/release"
  printf 'archive' >"$dir/release/revenium-go-sdk-v9.9.9.tar.gz"
  sha="$(sha256_of "$dir/release/revenium-go-sdk-v9.9.9.tar.gz")"

  write_report "$dir/clean.json" clean "$sha"
  "$checker" "$dir/clean.json" "$dir/release" >/dev/null || fail "require-scanned-archive: a clean matching report was refused"

  write_report "$dir/threat.json" threat "$sha"
  expect_failure scanned-threat "verdict is threat, not clean" "$checker" "$dir/threat.json" "$dir/release"

  printf '{"verdict":"error","error":"freshclam failed"}\n' >"$dir/error.json"
  expect_failure scanned-error "verdict is error, not clean" "$checker" "$dir/error.json" "$dir/release"

  printf 'not json' >"$dir/broken.json"
  expect_failure scanned-broken "not readable JSON" "$checker" "$dir/broken.json" "$dir/release"

  expect_failure scanned-missing "no scan report at" "$checker" "$dir/missing.json" "$dir/release"

  mkdir -p "$dir/empty"
  expect_failure scanned-empty "holds no files to publish" "$checker" "$dir/clean.json" "$dir/empty"

  write_report "$dir/other.json" clean "$(printf 'other' | sha256sum | cut -d' ' -f1)"
  expect_failure scanned-other "are not the files the scan report lists" "$checker" "$dir/other.json" "$dir/release"

  printf 'extra' >"$dir/release/unscanned.tar.gz"
  expect_failure scanned-extra "are not the files the scan report lists" "$checker" "$dir/clean.json" "$dir/release"
}

new_tag_fixture() {
  local fixture="$work/$1" module
  git init -q --bare "$fixture/origin.git"
  git init -q "$fixture/repo"
  for module in core openai webhooks examples scripts/tool; do
    mkdir -p "$fixture/repo/$module"
    printf 'module example.invalid/%s\n' "$module" >"$fixture/repo/$module/go.mod"
  done
  printf 'module example.invalid\n' >"$fixture/repo/go.mod"
  git -C "$fixture/repo" add -A
  git -C "$fixture/repo" commit -q -m fixture
  git -C "$fixture/repo" remote add origin "$fixture/origin.git"
  git -C "$fixture/repo" push -q origin HEAD:refs/heads/main
  printf '%s' "$fixture"
}

push_tags() {
  (cd "$1/repo" && "$script_dir/push-release-tags.sh" "$2" "$3")
}

test_push_release_tags() {
  local fixture sha tags tag

  fixture="$(new_tag_fixture tagged)"
  sha="$(git -C "$fixture/repo" rev-parse HEAD)"
  push_tags "$fixture" 9.9.9 "$sha" >"$work/tagged.out" 2>&1 ||
    fail "push-release-tags: tagging a fresh version failed: $(cat "$work/tagged.out")"
  tags="$(git -C "$fixture/origin.git" tag --list | sort)"
  [ "$tags" = "$(printf '%s\n' core/v9.9.9 openai/v9.9.9 v9.9.9 webhooks/v9.9.9 | sort)" ] ||
    fail "push-release-tags: origin holds $(printf '%s\n' "$tags" | tr '\n' ' ')instead of core, openai, webhooks and the root"
  for tag in $tags; do
    [ "$(git -C "$fixture/origin.git" cat-file -t "$tag")" = tag ] || fail "push-release-tags: $tag is not annotated"
    [ "$(git -C "$fixture/origin.git" rev-parse "$tag^{commit}")" = "$sha" ] || fail "push-release-tags: $tag is not on $sha"
  done

  fixture="$(new_tag_fixture root-exists)"
  sha="$(git -C "$fixture/repo" rev-parse HEAD)"
  git -C "$fixture/repo" tag -a v9.9.9 -m existing
  git -C "$fixture/repo" push -q origin refs/tags/v9.9.9
  git -C "$fixture/repo" tag -d v9.9.9 >/dev/null
  expect_failure tags-exist "these tags already exist, so nothing was tagged: v9.9.9" push_tags "$fixture" 9.9.9 "$sha"
  [ "$(git -C "$fixture/origin.git" tag --list)" = v9.9.9 ] || fail "push-release-tags: tags were pushed although v9.9.9 existed"

  fixture="$(new_tag_fixture moved)"
  sha="$(git -C "$fixture/repo" rev-parse HEAD)"
  git -C "$fixture/repo" commit -q --allow-empty -m later
  expect_failure tags-other-commit "the checkout is not commit $sha" push_tags "$fixture" 9.9.9 "$sha"
  [ -z "$(git -C "$fixture/origin.git" tag --list)" ] || fail "push-release-tags: tags were pushed from another commit"

  expect_failure tags-bad-version "version 9.9 is not X.Y.Z" push_tags "$fixture" 9.9 "$sha"
}

require_workflow() {
  jq -e "$2" "$work/release-workflow.json" >/dev/null || fail "release workflow: $1"
}

test_release_workflow() {
  python3 -c 'import json, sys, yaml; json.dump(yaml.load(sys.stdin, Loader=yaml.BaseLoader), sys.stdout)' \
    <"$script_dir/../../.github/workflows/release.yml" >"$work/release-workflow.json"

  require_workflow "a pushed tag must not start a release, because customers can fetch a tag before any scan" \
    '.on | has("push") | not'
  require_workflow "the scan must cover the archive and the go.mod of every tagged module" \
    '[.jobs.scan.steps[] | select(.uses // "" | startswith("revenium/.github/malware-scan@"))]
      | length == 1 and .[0].with.path == "release" and (.[0].with.lockfiles | test("needs\\.build\\.outputs\\.lockfiles"))'
  require_workflow "a failed scan may only be tolerated on an EICAR test run, and only on the scanner step" \
    '(.jobs.scan | has("continue-on-error") | not)
      and ([.jobs.scan.steps[] | select(.uses // "" | startswith("revenium/.github/malware-scan@"))][0]
        | (.["continue-on-error"] // "false") | . == "false" or test("inputs\\.inject_eicar"))'
  require_workflow "the tag job must wait for the scan and be skipped when the scan fails" \
    '.jobs.tag | ([.needs] | flatten | any(. == "scan")) and (.if | test("always\\(|cancelled\\(|failure\\(") | not)'
  require_workflow "an EICAR test run must never reach the tag job" \
    '.jobs.tag.if | test("!inputs\\.inject_eicar")'
  require_workflow "the tag job must match the archive against the clean scan report before pushing any tag" \
    '.jobs.tag.steps | map(.run // "")
      | [(map(test("require-scanned-archive\\.sh")) | index(true)), (map(test("push-release-tags\\.sh")) | index(true))]
      | all(. != null) and .[0] < .[1]'
  require_workflow "an EICAR test run must fail unless the scanner step failed and ClamAV reported the test file" \
    '(.jobs.scan.outputs["scanner-outcome"] | test("steps\\.malware-scan\\.outcome"))
      and (.jobs["eicar-refused"] | (.if | test("inputs\\.inject_eicar"))
        and ([.steps[].env.SCANNER_OUTCOME // "" | test("needs\\.scan\\.outputs\\.scanner-outcome")] | any)
        and ([.steps[].run // "" | test("clamav\\.result == \"threat\"")] | any))'
  require_workflow "the GitHub release must come after the tags and carry the scan report" \
    '.jobs.release | ([.needs] | flatten | any(. == "tag"))
      and ([.steps[].run // "" | test("gh release create [^\n]*scan-report/report\\.json")] | any)'
  require_workflow "the release runs in the public repository, which GitHub refuses to let call a reusable workflow from a private one" \
    '[.jobs[] | .uses // empty | select(test("-internal/"))] | length == 0'
}

run_archive_step() {
  local fixture="$1" inject_eicar="$2"
  jq -r '.jobs.build.steps[] | select(.name | startswith("Archive")) | .run' \
    "$work/release-workflow.json" >"$fixture/archive-step.sh"
  (cd "$fixture/repo" && RUNNER_TEMP="$fixture" VERSION=9.9.9 SHA="$(git rev-parse HEAD)" INJECT_EICAR="$inject_eicar" \
    bash -eo pipefail "$fixture/archive-step.sh")
  printf '%s' "$fixture/repo/release/revenium-go-sdk-v9.9.9.tar.gz"
}

test_release_archive() {
  local standard_eicar_sha256=275a021bbfb6489e54d471899f7db9d1663fc695ec2fe2a2c4538aabf651fd0f fixture archive listing

  archive="$(run_archive_step "$(new_tag_fixture eicar-archive)" true)"
  [ "$(tar -xzOf "$archive" revenium-go-sdk/eicar.com | sha256sum | cut -d' ' -f1)" = "$standard_eicar_sha256" ] ||
    fail "release archive: an EICAR test run does not put the standard EICAR test file in the scanned archive"

  fixture="$(new_tag_fixture plain-archive)"
  printf 'core/go.mod export-ignore\n' >"$fixture/repo/.gitattributes"
  git -C "$fixture/repo" add .gitattributes
  git -C "$fixture/repo" commit -q -m "export-ignore core/go.mod"
  archive="$(run_archive_step "$fixture" false)"
  listing="$(tar -tzf "$archive")"
  [[ $'\n'"$listing"$'\n' == *$'\n'revenium-go-sdk/core/go.mod$'\n'* ]] ||
    fail "release archive: the scanned archive leaves out core/go.mod, which go get still delivers, although .gitattributes marks it export-ignore"
  [[ "$listing" != *eicar* ]] || fail "release archive: a real release carries the EICAR test file"
}

test_release_workflow
test_release_archive
test_release_modules
test_changelog_version
test_release_notes
test_require_scanned_archive
test_push_release_tags

printf 'release script tests passed\n'
