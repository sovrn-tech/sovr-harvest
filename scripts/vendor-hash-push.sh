#!/usr/bin/env bash
# Write the vendorHash that Nix calculated to nix/package.nix, commit the
# change, and push it to the branch of the pull request.
#
# The environment supplies these values:
#   HASH         the vendorHash that Nix calculated
#   HEAD_REF     the branch of the pull request
#   EXPECTED_SHA the commit that the calculation used
set -euo pipefail

# The whole value must be one SHA-256 hash. A value with more than one line
# is not a hash, and it would add commands to the sed expression below.
if ! [[ "$HASH" =~ ^sha256-[A-Za-z0-9+/]{43}=$ ]]; then
	echo "::error::The calculated vendorHash is not a SHA-256 hash."
	exit 1
fi

# The pattern is the pattern that scripts/vendor-hash-read.sh uses to read the
# hash. Thus, the script replaces only the line that the read script found, and
# it keeps the indentation of that line.
sed -i "s|^\( *\)vendorHash = \"sha256-[^\"]*\";$|\1vendorHash = \"$HASH\";|" nix/package.nix

git commit \
	-m "Update vendorHash for the new Go modules [dependabot skip]" \
	-m "The Nix build failed because Dependabot changed the Go module set but not vendorHash." \
	-m "Write the vendorHash that Nix calculated from go.mod and go.sum." \
	-- nix/package.nix

# The lease makes Git reject the push if the branch was deleted or moved after
# the calculation. A push without a lease recreates a deleted branch.
git push --force-with-lease="refs/heads/$HEAD_REF:$EXPECTED_SHA" \
	origin "HEAD:refs/heads/$HEAD_REF"
