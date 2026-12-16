#!/usr/bin/env bash
# Reads a Semgrep JSON report, annotates each finding, and exits 1 if any
# finding is blocking: ERROR, or CRITICAL/HIGH on rules that use the newer
# severity scale. Usage: gate.sh <report.json>
set -euo pipefail

report="$1"
summary="${GITHUB_STEP_SUMMARY:-/dev/null}"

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
