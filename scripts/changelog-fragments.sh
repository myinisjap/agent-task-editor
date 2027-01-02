#!/usr/bin/env bash
# Join changelog.d/*.md fragments into CHANGELOG.md's [Unreleased] section.
#
# Usage: changelog-fragments.sh [--check] [--root DIR]
#   --check     validate fragments only; change nothing
#   --root DIR  repo root (default: this script's parent dir)
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CHECK=0
while [ $# -gt 0 ]; do
  case "$1" in
    --check) CHECK=1 ;;
    --root) ROOT="${2:?--root needs a directory}"; shift ;;
    *) echo "usage: $0 [--check] [--root DIR]" >&2; exit 2 ;;
  esac
  shift
done

CL="$ROOT/CHANGELOG.md"
DIR="$ROOT/changelog.d"

frags=()
if [ -d "$DIR" ]; then
  while IFS= read -r f; do
    [ -n "$f" ] && frags+=("$f")
  done < <(
    for f in "$DIR"/*.md; do
      [ -f "$f" ] || continue
      [ "$(basename "$f")" = "README.md" ] && continue
      echo "$f"
    done | LC_ALL=C sort
  )
fi

bad=0
fail() { echo "::error file=changelog.d/$1::$2" >&2; echo "error: changelog.d/$1: $2" >&2; bad=1; }
for f in ${frags[@]+"${frags[@]}"}; do
  n="$(basename "$f")"
  if ! grep -q '^### ' "$f"; then
    fail "$n" "no '### ' heading (expected e.g. '### Added' followed by bullets)"
    continue
  fi
  first="$(grep -m1 '[^[:space:]]' "$f" || true)"
  case "$first" in
    '### '*) ;;
    *) fail "$n" "first non-blank line must be a '### ' heading" ;;
  esac
  if grep -qE '^##? ' "$f"; then
    fail "$n" "contains a '# ' or '## ' heading; only '### ' headings are allowed"
  fi
done
[ "$bad" -eq 0 ] || exit 1

if [ "$CHECK" -eq 1 ]; then
  echo "changelog-fragments: ${#frags[@]} fragment(s) ok"
  exit 0
fi
if [ "${#frags[@]}" -eq 0 ]; then
  echo "changelog-fragments: no fragments"
  exit 0
fi
if ! grep -q '^## \[Unreleased\]' "$CL" 2>/dev/null; then
  echo "error: $CL has no '## [Unreleased]' section" >&2
  exit 1
fi

tmpfrag="$(mktemp)"
trap 'rm -f "$tmpfrag" "$CL.tmp"' EXIT
for f in "${frags[@]}"; do
  # trim trailing blank lines, then separate with one blank line
  awk '{l[NR]=$0} END{n=NR; while(n>0 && l[n] ~ /^[[:space:]]*$/) n--; for(i=1;i<=n;i++) print l[i]}' "$f" >> "$tmpfrag"
  echo >> "$tmpfrag"
done

awk -v frag="$tmpfrag" '
  function emit(   line, i) {
    # drop buffered trailing blanks, then one blank, fragments
    for (i = 1; i <= nb; i++) if (keep[i] != "") print keep[i]
    nb = 0
    print ""
    while ((getline line < frag) > 0) print line
    close(frag)
  }
  function flushbuf(   i) { for (i = 1; i <= nb; i++) print keep[i]; nb = 0 }
  /^## \[Unreleased\]/ { print; inrel = 1; nb = 0; next }
  inrel && /^## \[/ { emit(); inrel = 0; print; next }
  inrel {
    if ($0 ~ /^[[:space:]]*$/) { keep[++nb] = "" ; pend++ ; next }
    # non-blank: print pending blanks first
    for (i = 1; i <= nb; i++) print ""
    nb = 0
    print; next
  }
  { print }
  END { if (inrel) { nb = 0; print ""; while ((getline line < frag) > 0) { if (line == "" ) { } ; print line } } }
' "$CL" > "$CL.tmp"
mv "$CL.tmp" "$CL"
rm -f "${frags[@]}"
echo "changelog-fragments: joined ${#frags[@]} fragment(s) into [Unreleased]"
