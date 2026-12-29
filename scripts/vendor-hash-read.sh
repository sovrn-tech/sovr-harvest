#!/usr/bin/env bash
# Read the vendorHash that scripts/update-vendor-hash.sh wrote to
# nix/package.nix, and write it to the GitHub output file GITHUB_OUTPUT.
#
# The file nix/package.nix must have exactly one vendorHash line with a sha256
# hash. Without this check, the workflow ends without an error if the line has
# another format. The script scripts/vendor-hash-push.sh uses the same pattern.
set -euo pipefail

mapfile -t hashes < <(
	sed -n 's/^ *vendorHash = "\(sha256-[^"]*\)";$/\1/p' nix/package.nix
)

if [ "${#hashes[@]}" -ne 1 ]; then
	echo "::error::nix/package.nix must have exactly one vendorHash line with a sha256 hash. It has ${#hashes[@]}."
	exit 1
fi

echo "hash=${hashes[0]}" >>"$GITHUB_OUTPUT"
