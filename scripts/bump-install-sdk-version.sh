#!/bin/sh
# Update the pinned SDK_VERSION assignment in install.sh (the first line that
# matches ^SDK_VERSION="..."). Leaves SDK_VERSION="$2" and other mentions alone.
#
# Usage: bump-install-sdk-version.sh [--require-newer] <install.sh> <version>
#
# --require-newer  no-op (exit 0) if the file is already at a higher pin than
#                  <version>. Used by the scheduled job so a lagging npm lookup
#                  cannot roll the pin backwards. An explicit version from
#                  workflow_dispatch or repository_dispatch omits this flag.
#
# Prints one of:
#   unchanged <version>
#   updated <old> -> <new>
#   skipped <current> is newer than <version>
# Exits 1 on usage or validation errors.
set -eu

REQUIRE_NEWER=0
if [ "${1:-}" = "--require-newer" ]; then
  REQUIRE_NEWER=1
  shift
fi

if [ $# -ne 2 ]; then
  echo "usage: bump-install-sdk-version.sh [--require-newer] <install.sh> <version>" >&2
  exit 1
fi

FILE=$1
VERSION=$2
VERSION=${VERSION#v}

if ! printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
  echo "error: version must be X.Y.Z (got ${VERSION})" >&2
  exit 1
fi

if [ ! -f "$FILE" ]; then
  echo "error: not found: $FILE" >&2
  exit 1
fi

CURRENT=$(sed -n 's/^SDK_VERSION="\([^"]*\)"/\1/p' "$FILE" | head -n 1)
if [ -z "$CURRENT" ]; then
  echo "error: no SDK_VERSION pin in $FILE" >&2
  exit 1
fi

if [ "$CURRENT" = "$VERSION" ]; then
  echo "unchanged $VERSION"
  exit 0
fi

if [ "$REQUIRE_NEWER" -eq 1 ]; then
  # Exit 0 if current > target (skip); exit 1 if current < target (proceed).
  if awk -v a="$CURRENT" -v b="$VERSION" 'BEGIN {
    n = split(a, A, ".");
    m = split(b, B, ".");
    for (i = 1; i <= 3; i++) {
      ai = (i <= n) ? A[i] + 0 : 0;
      bi = (i <= m) ? B[i] + 0 : 0;
      if (ai > bi) exit 0;
      if (ai < bi) exit 1;
    }
    exit 1
  }'; then
    echo "skipped $CURRENT is newer than $VERSION"
    exit 0
  fi
fi

TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT

# Replace only the first ^SDK_VERSION="..." assignment.
awk -v newver="$VERSION" '
  $0 ~ /^SDK_VERSION="/ {
    if (replaced++) { print; next }
    print "SDK_VERSION=\"" newver "\""
    next
  }
  { print }
' "$FILE" > "$TMP"

NEW=$(sed -n 's/^SDK_VERSION="\([^"]*\)"/\1/p' "$TMP" | head -n 1)
if [ "$NEW" != "$VERSION" ]; then
  echo "error: failed to write pin $VERSION to $FILE" >&2
  exit 1
fi

# The option parser assignment must still be a variable write, not a pin.
if grep -q '^SDK_VERSION="\$2"$' "$FILE"; then
  if ! grep -q '^SDK_VERSION="\$2"$' "$TMP"; then
    echo "error: refused to rewrite SDK_VERSION=\"\$2\" in $FILE" >&2
    exit 1
  fi
fi

cp "$TMP" "$FILE"
echo "updated $CURRENT -> $VERSION"
