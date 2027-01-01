#!/usr/bin/env bash
# Tests for scripts/changelog-fragments.sh.
set -euo pipefail

SCRIPT="$(cd "$(dirname "$0")" && pwd)/changelog-fragments.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

fail() { echo "FAIL: $*"; exit 1; }

setup() {
  R="$TMP/$1"
  mkdir -p "$R/changelog.d"
  cat > "$R/CHANGELOG.md" <<'EOC'
# Changelog

## [Unreleased]

### Fixed

- existing fix

## [0.1.0] - 2024-01-01

### Added

- old thing
EOC
  echo "# readme" > "$R/changelog.d/README.md"
}

unreleased() { awk '/^## \[Unreleased\]/{f=1;next}/^## \[/{f=0}f' "$R/CHANGELOG.md"; }
released() { awk '/^## \[0.1.0\]/{f=1}f' "$R/CHANGELOG.md"; }
line_of() { unreleased | grep -n -F -- "$1" | head -n1 | cut -d: -f1; }

# --- several fragments, sorted order, existing content kept
setup multi
released > "$TMP/old-release"
printf '### Added\n\n- bullet two\n' > "$R/changelog.d/b-two.md"
printf '### Added\n\n- bullet one\n\n\n' > "$R/changelog.d/a-one.md"
"$SCRIPT" --root "$R" >/dev/null || fail "join failed"
[ -f "$R/changelog.d/README.md" ] || fail "README removed"
[ ! -e "$R/changelog.d/a-one.md" ] && [ ! -e "$R/changelog.d/b-two.md" ] || fail "fragments not deleted"
for s in "existing fix" "bullet one" "bullet two"; do
  unreleased | grep -qF -- "$s" || fail "missing '$s'"
done
e=$(line_of "existing fix"); a=$(line_of "bullet one"); b=$(line_of "bullet two")
[ "$e" -lt "$a" ] && [ "$a" -lt "$b" ] || fail "bad order ($e $a $b)"
[ "$(unreleased | grep -c '^### Added')" = 2 ] || fail "expected both Added headings"
released | cmp -s - "$TMP/old-release" || fail "released section changed"

# --- no fragments: no-op
setup none
cp "$R/CHANGELOG.md" "$TMP/before"
"$SCRIPT" --root "$R" >/dev/null || fail "no-fragment run failed"
cmp -s "$R/CHANGELOG.md" "$TMP/before" || fail "CHANGELOG changed with no fragments"
[ -f "$R/changelog.d/README.md" ] || fail "README removed"

# --- --check keeps files
setup check
printf '### Added\n\n- ok\n' > "$R/changelog.d/good.md"
cp "$R/CHANGELOG.md" "$TMP/before"
"$SCRIPT" --check --root "$R" >/dev/null || fail "--check failed on good fragment"
[ -f "$R/changelog.d/good.md" ] || fail "--check deleted fragment"
cmp -s "$R/CHANGELOG.md" "$TMP/before" || fail "--check changed CHANGELOG"

# --- malformed fragments
for kind in nohead h2 empty; do
  setup "bad-$kind"
  printf '### Added\n\n- ok\n' > "$R/changelog.d/good.md"
  case $kind in
    nohead) printf -- '- just a bullet\n' > "$R/changelog.d/bad.md" ;;
    h2) printf '### Added\n\n- x\n\n## [1.0.0]\n\n- y\n' > "$R/changelog.d/bad.md" ;;
    empty) : > "$R/changelog.d/bad.md" ;;
  esac
  cp "$R/CHANGELOG.md" "$TMP/before"
  for mode in "" "--check"; do
    if out="$("$SCRIPT" $mode --root "$R" 2>&1)"; then fail "$kind $mode: expected failure"; fi
    echo "$out" | grep -q 'bad.md' || fail "$kind $mode: output does not name bad.md"
    cmp -s "$R/CHANGELOG.md" "$TMP/before" || fail "$kind $mode: CHANGELOG changed"
    [ -f "$R/changelog.d/good.md" ] && [ -f "$R/changelog.d/bad.md" ] || fail "$kind $mode: fragments touched"
  done
done

# --- the repo's own fragments are valid
"$SCRIPT" --check >/dev/null || fail "repo fragments invalid"

echo "test-changelog-fragments: ok"
