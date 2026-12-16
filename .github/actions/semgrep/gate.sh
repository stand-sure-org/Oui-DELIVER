#!/usr/bin/env bash
# Reads a Semgrep JSON report, annotates each finding, and exits 1 if any
# finding has ERROR severity. Usage: gate.sh <report.json>
set -euo pipefail

report="$1"
summary="${GITHUB_STEP_SUMMARY:-/dev/null}"

annotation_level() {
  case "$1" in
    ERROR) echo error ;;
    WARNING) echo warning ;;
    *) echo notice ;;
  esac
}

jq -r '.results[] | [.extra.severity, .path, (.start.line|tostring), .check_id, (.extra.message|gsub("\n"; " "))] | @tsv' "$report" |
  while IFS=$'\t' read -r severity path line rule message; do
    echo "::$(annotation_level "$severity") file=${path},line=${line},title=${rule}::${message}"
  done

count() { jq --arg s "$1" '[.results[] | select(.extra.severity == $s)] | length' "$report"; }
errors=$(count ERROR)
warnings=$(count WARNING)
total=$(jq '.results | length' "$report")

{
  echo "### Semgrep"
  echo "${total} finding(s): ${errors} ERROR, ${warnings} WARNING. Only ERROR fails the check."
} >> "$summary"
echo "Semgrep: ${total} finding(s), ${errors} ERROR, ${warnings} WARNING"

if [ "$errors" -gt 0 ]; then
  echo "::error::Semgrep found ${errors} ERROR-severity finding(s)"
  exit 1
fi
