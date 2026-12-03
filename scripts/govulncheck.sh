#!/usr/bin/env bash
# Run govulncheck. Fail on each called vulnerability that is not accepted.
set -euo pipefail

# Accepted vulnerabilities. Add a reason for each ID.
# GO-2026-5932: golang.org/x/crypto/openpgp has no fix. The 1Password SDK
# imports the package. No replacement for the SDK exists yet.
accepted='["GO-2026-5932"]'

report=$(mktemp)
trap 'rm -f "$report"' EXIT
govulncheck -format json ./... >"$report"

failed=$(jq -r --argjson accepted "$accepted" '
  select(.finding and .finding.trace[0].function != null)
  | .finding.osv
  | select(. as $id | $accepted | index($id) | not)' "$report" | sort -u)

if [ -n "$failed" ]; then
  echo "Vulnerabilities that are not accepted:" >&2
  echo "$failed" >&2
  exit 1
fi
echo "govulncheck: no vulnerabilities, except accepted ones."
