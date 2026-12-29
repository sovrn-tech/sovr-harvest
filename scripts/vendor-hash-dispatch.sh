#!/usr/bin/env bash
# Start CI on the branch of the pull request.
#
# A push with GITHUB_TOKEN does not start CI. A manual run does start it.
#
# The environment supplies these values:
#   GH_TOKEN          the token for the GitHub API
#   GITHUB_REPOSITORY the repository in owner/name form
#   HEAD_REF          the branch of the pull request
set -euo pipefail

gh workflow run ci.yml --repo "$GITHUB_REPOSITORY" --ref "$HEAD_REF"
