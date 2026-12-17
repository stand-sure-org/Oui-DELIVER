#!/usr/bin/env bash
# Reads a Semgrep JSON report, annotates each finding, and exits 1 if any
# finding is blocking: ERROR, or CRITICAL/HIGH on rules that use the newer
# severity scale. Also fails if the scan itself broke, since that report has
# no findings and would look clean. Usage: gate.sh <report.json>
set -euo pipefail

report="$1"
summary="${GITHUB_STEP_SUMMARY:-/dev/null}"

if ! jq -e '.results | type == "array"' "$report" > /dev/null 2>&1; then
  echo "::error::Semgrep wrote no usable report; the scan did not complete"
  exit 2
fi

# level "warn" (e.g. a file Semgrep can only partly parse) is routine.
scan_errors=$(jq -r '.errors[]? | select(.level == "error") | .message // .type | tostring | gsub("\n"; " ")' "$report")
if [ -n "$scan_errors" ]; then
  while IFS= read -r message; do
    echo "::error::Semgrep scan failed: ${message}"
  done <<< "$scan_errors"
  exit 2
fi

annotation_level() {
  case "$1" in
    ERROR|CRITICAL|HIGH) echo error ;;
    WARNING|MEDIUM) echo warning ;;
    *) echo notice ;;
  esac
}

jq -r '.results[] | [.extra.severity, .path, (.start.line|tostring), .check_id, (.extra.message|gsub("\n"; " "))] | @tsv' "$report" |
  while IFS=$'\t' read -r severity path line rule message; do
    echo "::$(annotation_level "$severity") file=${path},line=${line},title=${rule}::${message}"
  done

count() { jq --argjson s "$1" '[.results[] | select(.extra.severity as $v | $s | index($v))] | length' "$report"; }
errors=$(count '["ERROR","CRITICAL","HIGH"]')
warnings=$(count '["WARNING","MEDIUM"]')
total=$(jq '.results | length' "$report")

{
  echo "### Semgrep"
  echo "${total} finding(s): ${errors} blocking (ERROR/CRITICAL/HIGH), ${warnings} WARNING/MEDIUM. Only blocking findings fail the check."
} >> "$summary"
echo "Semgrep: ${total} finding(s), ${errors} blocking, ${warnings} WARNING/MEDIUM"

if [ "$errors" -gt 0 ]; then
  echo "::error::Semgrep found ${errors} blocking finding(s) (ERROR/CRITICAL/HIGH)"
  exit 1
fi
