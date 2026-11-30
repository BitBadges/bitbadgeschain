#!/bin/sh
# Unit tests for bump-install-sdk-version.sh. No network, no git.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
SCRIPT="$ROOT/scripts/bump-install-sdk-version.sh"
WORKDIR=$(mktemp -d)
trap 'rm -rf "$WORKDIR"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

write_fixture() {
  # Minimal stand-in for install.sh: a pin, an option-parser write, and a use.
  cat > "$1" <<'FIXTURE'
#!/bin/sh
# Pinned bitbadges SDK CLI version (npm package `bitbadges`). Bump on SDK releases.
SDK_VERSION="0.45.15"
# later in the option parser:
    --sdk-version)
      SDK_VERSION="$2"
      shift 2
      ;;
echo "bitbadges@${SDK_VERSION}"
FIXTURE
}

chmod +x "$SCRIPT"

# --- update ---
write_fixture "$WORKDIR/install.sh"
out=$("$SCRIPT" "$WORKDIR/install.sh" "0.45.16")
[ "$out" = "updated 0.45.15 -> 0.45.16" ] || fail "update output: $out"
grep -q '^SDK_VERSION="0.45.16"$' "$WORKDIR/install.sh" || fail "pin not updated"
grep -q '^      SDK_VERSION="\$2"$' "$WORKDIR/install.sh" || fail "option parser assignment was rewritten"
grep -q 'bitbadges@${SDK_VERSION}' "$WORKDIR/install.sh" || fail "usage line was rewritten"

# --- strip leading v ---
write_fixture "$WORKDIR/install.sh"
out=$("$SCRIPT" "$WORKDIR/install.sh" "v0.45.16")
[ "$out" = "updated 0.45.15 -> 0.45.16" ] || fail "v-prefix output: $out"

# --- idempotent ---
write_fixture "$WORKDIR/install.sh"
out=$("$SCRIPT" "$WORKDIR/install.sh" "0.45.15")
[ "$out" = "unchanged 0.45.15" ] || fail "unchanged output: $out"
grep -q '^SDK_VERSION="0.45.15"$' "$WORKDIR/install.sh" || fail "idempotent rewrote the file"

# --- require-newer: skip downgrade ---
write_fixture "$WORKDIR/install.sh"
out=$("$SCRIPT" --require-newer "$WORKDIR/install.sh" "0.45.14")
[ "$out" = "skipped 0.45.15 is newer than 0.45.14" ] || fail "require-newer skip: $out"
grep -q '^SDK_VERSION="0.45.15"$' "$WORKDIR/install.sh" || fail "require-newer rewrote on skip"

# --- require-newer: allow upgrade ---
write_fixture "$WORKDIR/install.sh"
out=$("$SCRIPT" --require-newer "$WORKDIR/install.sh" "0.46.0")
[ "$out" = "updated 0.45.15 -> 0.46.0" ] || fail "require-newer upgrade: $out"

# --- explicit downgrade allowed without the flag ---
write_fixture "$WORKDIR/install.sh"
out=$("$SCRIPT" "$WORKDIR/install.sh" "0.45.14")
[ "$out" = "updated 0.45.15 -> 0.45.14" ] || fail "explicit downgrade: $out"

# --- invalid version ---
write_fixture "$WORKDIR/install.sh"
if out=$("$SCRIPT" "$WORKDIR/install.sh" "latest" 2>"$WORKDIR/err"); then
  fail "invalid version should fail, got: $out"
fi
grep -q 'version must be X.Y.Z' "$WORKDIR/err" || fail "invalid version error text"

if out=$("$SCRIPT" "$WORKDIR/install.sh" "0.45.16-rc.1" 2>"$WORKDIR/err"); then
  fail "prerelease should fail, got: $out"
fi

# --- missing file ---
if "$SCRIPT" "$WORKDIR/missing.sh" "0.45.16" 2>"$WORKDIR/err"; then
  fail "missing file should fail"
fi

# --- missing pin ---
printf '#!/bin/sh\necho hi\n' > "$WORKDIR/nopin.sh"
if "$SCRIPT" "$WORKDIR/nopin.sh" "0.45.16" 2>"$WORKDIR/err"; then
  fail "missing pin should fail"
fi
grep -q 'no SDK_VERSION pin' "$WORKDIR/err" || fail "missing pin error text"

# --- usage ---
if "$SCRIPT" 2>"$WORKDIR/err"; then
  fail "usage should fail"
fi

echo "OK: bump-install-sdk-version_test.sh"
