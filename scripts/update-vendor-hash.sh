#!/usr/bin/env sh
# Update vendorHash in nix/package.nix after a change to go.mod or go.sum.
#
# Dependabot changes go.mod and go.sum, but it does not run Nix. Thus, run
# this script on each Dependabot Go module pull request before you merge it.
#
# The script sets a false hash, asks Nix for the correct hash, and writes it
# back. If Nix does not report a hash, the script restores the file.
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
file="nix/package.nix"
backup="$file.bak"

cd "$root"

if ! grep -q 'vendorHash = "sha256-' "$file"; then
	echo "error: no vendorHash sha256 line in $file" >&2
	exit 1
fi

cp "$file" "$backup"
trap 'mv "$backup" "$file"' EXIT

sed 's|vendorHash = "sha256-[^"]*"|vendorHash = lib.fakeHash|' "$file" > "$file.tmp"
mv "$file.tmp" "$file"

# Nix prints the correct hash when a fixed-output hash does not match.
got=$(nix build .#default --no-link 2>&1 | sed -n 's/^ *got: *//p' | head -n 1 || true)

if [ -z "$got" ]; then
	echo "error: Nix did not report a vendorHash. The build error follows:" >&2
	nix build .#default --no-link >&2 || true
	exit 1
fi

sed "s|vendorHash = lib.fakeHash|vendorHash = \"$got\"|" "$file" > "$file.tmp"
mv "$file.tmp" "$file"
trap - EXIT
rm -f "$backup"

echo "vendorHash = \"$got\""
