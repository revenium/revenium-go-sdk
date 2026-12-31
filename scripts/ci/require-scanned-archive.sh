#!/usr/bin/env bash
set -euo pipefail

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  exit 1
}

[ $# -eq 2 ] || {
  printf 'Usage: %s <scan report.json> <folder of scanned files>\n' "$0" >&2
  exit 2
}

report="$1"
folder="$2"

[ -f "$report" ] || fail "no scan report at $report"
[ -d "$folder" ] || fail "no folder of scanned files at $folder"

verdict="$(jq -r '.verdict' "$report")" || fail "the scan report $report is not readable JSON"
[ "$verdict" = "clean" ] || fail "the scan report verdict is $verdict, not clean"

actual="$(find "$folder" -type f -exec sha256sum {} + | cut -d' ' -f1 | sort)"
[ -n "$actual" ] || fail "$folder holds no files to publish"

scanned="$(jq -r '.files[].sha256' "$report" | sort)"
[ "$actual" = "$scanned" ] || fail "the files in $folder are not the files the scan report lists as scanned"

printf 'The files in %s are the ones the clean scan report lists\n' "$folder"
