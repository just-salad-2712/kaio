#!/usr/bin/env bash
# Blocks commits containing private identifiers listed in the git-ignored
# .kaio-denylist file (one extended regex per line, '#' for comments).
# Each contributor keeps their own list: employer names, internal domains,
# cluster names, registry hosts, account IDs, ...
set -euo pipefail

DENYLIST="$(git rev-parse --show-toplevel)/.kaio-denylist"
[[ -f "$DENYLIST" ]] || exit 0

patterns="$(grep -vE '^\s*(#|$)' "$DENYLIST" || true)"
[[ -n "$patterns" ]] || exit 0

# Only inspect added lines of staged changes; never print the matched pattern.
if git diff --cached -U0 --no-color \
   | grep -E '^\+[^+]' \
   | grep -qiE -f <(printf '%s\n' "$patterns"); then
  echo "✋ Staged changes match an entry in .kaio-denylist."
  echo "   Remove private identifiers (use example.com / demo-cluster) and retry."
  exit 1
fi
