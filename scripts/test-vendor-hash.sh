#!/usr/bin/env bash
# Test the scripts of the vendorHash workflow.
#
# Each test runs a script in a temporary Git repository that pushes to a local
# bare remote. A stub replaces the gh command. The test also reads the workflow
# file, because a re-run of a failed dispatch must not commit or push again.
set -euo pipefail

# The test must find the scripts in its own directory, not through CDPATH.
unset CDPATH
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
read_script="$root/scripts/vendor-hash-read.sh"
push_script="$root/scripts/vendor-hash-push.sh"
dispatch_script="$root/scripts/vendor-hash-dispatch.sh"
workflow="$root/.github/workflows/vendor-hash.yml"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Git must not read the configuration of the user who runs the test.
export GIT_CONFIG_NOSYSTEM=1
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_AUTHOR_NAME=vendor-hash-test
export GIT_AUTHOR_EMAIL=vendor-hash-test@example.invalid
export GIT_COMMITTER_NAME=vendor-hash-test
export GIT_COMMITTER_EMAIL=vendor-hash-test@example.invalid

# repeat CHARACTER COUNT prints CHARACTER COUNT times.
repeat() {
	printf '%*s' "$2" '' | tr ' ' "$1"
}

old_hash="sha256-$(repeat a 43)="
new_hash="sha256-$(repeat b 43)="
commented_hash="sha256-$(repeat c 43)="
short_hash="sha256-abc"
two_line_hash="sha256-$(repeat a 43)=
second line"

failures=0

# pass DESCRIPTION reports a test that passed.
pass() {
	echo "ok   - $1"
}

# failure DESCRIPTION reports a test that failed.
failure() {
	echo "FAIL - $1" >&2
	failures=$((failures + 1))
}

# check DESCRIPTION COMMAND... reports a pass if COMMAND exits 0. It reports a
# failure if COMMAND does not exit 0.
check() {
	local description=$1
	shift
	if "$@"; then
		pass "$description"
	else
		failure "$description"
	fi
}

# not COMMAND... runs COMMAND and returns 0 if COMMAND does not exit 0.
not() {
	if "$@"; then
		return 1
	fi
}

# setup NAME creates an empty repository and its bare remote. The repository
# holds nix/package.nix with the old hash. The branch of the pull request
# points to the commit that the calculation used. The pattern that
# scripts/vendor-hash-read.sh reads matches only the second line of the file.
setup() {
	repo="$work/$1"
	remote="$repo.git"
	branch="dependabot/go_modules/$1"
	git init -q --bare "$remote"
	git init -q -b main "$repo"
	mkdir -p "$repo/nix"
	printf '%s\n' \
		"# vendorHash = \"$commented_hash\";" \
		"    vendorHash = \"$old_hash\";" >"$repo/nix/package.nix"
	git -C "$repo" add nix/package.nix
	git -C "$repo" commit -qm "Add the package file."
	sha=$(git -C "$repo" rev-parse HEAD)
	git -C "$repo" remote add origin "$remote"
	git -C "$repo" push -q origin "HEAD:refs/heads/$branch"
}

# remote_sha prints the commit of the branch on the remote. It fails if the
# branch does not exist.
remote_sha() {
	git --git-dir="$remote" rev-parse --verify --quiet "refs/heads/$branch" 2>/dev/null
}

# run_push HASH runs the push script in the repository. The output goes to the
# file $work/output.
run_push() {
	(
		cd "$repo"
		HASH="$1" HEAD_REF="$branch" EXPECTED_SHA="$sha" bash "$push_script"
	) >"$work/output" 2>&1
}

# run_dispatch runs the dispatch script in the repository. The output goes to
# the file $work/output.
run_dispatch() {
	(
		cd "$repo"
		GITHUB_REPOSITORY=sovrn-tech/sovr-harvest HEAD_REF="$branch" bash "$dispatch_script"
	) >"$work/output" 2>&1
}

# run_read runs the read script in the directory $read_dir. The script writes
# to the GitHub output file $work/github-output. The output goes to the file
# $work/output.
run_read() {
	: >"$work/github-output"
	(
		cd "$read_dir"
		GITHUB_OUTPUT="$work/github-output" bash "$read_script"
	) >"$work/output" 2>&1
}

# The stub gh records each call in the file GH_STUB_LOG. It fails if the file
# GH_STUB_FAIL exists.
mkdir -p "$work/bin"
cat >"$work/bin/gh" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$GH_STUB_LOG"
if [ -e "$GH_STUB_FAIL" ]; then
	exit 1
fi
EOF
chmod +x "$work/bin/gh"
export PATH="$work/bin:$PATH"
export GH_STUB_LOG="$work/gh.log"
export GH_STUB_FAIL="$work/gh.fail"

# The workflow runs the scripts directly. Thus, they must be executable.
check "The read script is executable." test -x "$read_script"
check "The push script is executable." test -x "$push_script"
check "The dispatch script is executable." test -x "$dispatch_script"

# The read script writes one hash to the GitHub output file.
read_dir="$work/read"
mkdir -p "$read_dir/nix"
printf '%s\n' \
	"# vendorHash = \"$commented_hash\";" \
	"    vendorHash = \"$new_hash\";" >"$read_dir/nix/package.nix"
if run_read; then
	check "The read script writes the hash to the GitHub output file." \
		test "$(cat "$work/github-output")" = "hash=$new_hash"
else
	failure "The read script rejects the package file with one vendorHash line: $(cat "$work/output")"
fi

# test_read_refuses NAME CONTENT checks that the read script refuses the
# package file with CONTENT.
test_read_refuses() {
	printf '%s' "$2" >"$read_dir/nix/package.nix"
	if run_read; then
		failure "The read script accepts the package file with $1."
	else
		check "The read script stops with an error for $1." \
			grep -qF '::error::nix/package.nix must have exactly one vendorHash line' "$work/output"
		check "The read script writes no hash to the GitHub output file for $1." \
			test ! -s "$work/github-output"
	fi
}

test_read_refuses "no vendorHash line" "    vendorHash = lib.fakeHash;
"
test_read_refuses "a tab before the vendorHash line" "	vendorHash = \"$new_hash\";
"
test_read_refuses "a comment after the vendorHash line" "    vendorHash = \"$new_hash\"; # set by hand
"
test_read_refuses "two vendorHash lines" "    vendorHash = \"$new_hash\";
    vendorHash = \"$old_hash\";
"

# A correct hash updates the branch.
setup correct
if ! run_push "$new_hash"; then
	failure "A push with the correct hash fails: $(cat "$work/output")"
else
	git --git-dir="$remote" show "refs/heads/$branch:nix/package.nix" >"$work/remote-package.nix"
	git --git-dir="$remote" log --format=%B -1 "refs/heads/$branch" >"$work/remote-message"
	printf '%s\n' \
		"# vendorHash = \"$commented_hash\";" \
		"    vendorHash = \"$new_hash\";" >"$work/expected-package.nix"
	check "A push with the correct hash moves the branch." test "$(remote_sha)" != "$sha"
	check "A push with the correct hash replaces only the vendorHash line." \
		test "$(cat "$work/expected-package.nix")" = "$(cat "$work/remote-package.nix")"
	check "The commit message contains [dependabot skip]." \
		grep -qF '[dependabot skip]' "$work/remote-message"
fi

# A deleted branch stays deleted.
setup deleted
git --git-dir="$remote" update-ref -d "refs/heads/$branch"
check "A push to a deleted branch fails." not run_push "$new_hash"
check "The deleted branch does not exist after the push." not remote_sha

# A branch that moved after the calculation does not change.
setup moved
git -C "$repo" checkout -q -b other
printf '# The branch moved.\n' >>"$repo/nix/package.nix"
git -C "$repo" commit -qam "Move the branch."
git -C "$repo" push -q origin "other:refs/heads/$branch"
git -C "$repo" checkout -q --detach "$sha"
moved=$(remote_sha)
check "A push to a moved branch fails." not run_push "$new_hash"
check "A push to a moved branch leaves the branch unchanged." test "$(remote_sha)" = "$moved"

# test_bad_hash NAME VALUE checks that a push with VALUE stops at the hash
# guard, before the commit.
test_bad_hash() {
	setup "$1"
	check "A push with the $1 hash fails." not run_push "$2"
	check "A push with the $1 hash stops at the hash guard." \
		grep -qF '::error::The calculated vendorHash is not a SHA-256 hash.' "$work/output"
	check "A push with the $1 hash does not make a commit." \
		test "$(git -C "$repo" rev-parse HEAD)" = "$sha"
	check "A push with the $1 hash does not change nix/package.nix." \
		grep -qF "vendorHash = \"$old_hash\";" "$repo/nix/package.nix"
}

test_bad_hash short "$short_hash"
test_bad_hash two-line "$two_line_hash"

# A failed dispatch does not undo the push. The retry does not push again.
setup dispatch
if ! run_push "$new_hash"; then
	failure "The push before the dispatch fails: $(cat "$work/output")"
else
	pushed=$(remote_sha)
	want="workflow run ci.yml --repo sovrn-tech/sovr-harvest --ref $branch"
	: >"$GH_STUB_LOG"
	: >"$GH_STUB_FAIL"
	check "A dispatch with a failing gh fails." not run_dispatch
	check "A failing dispatch does not change the branch." test "$(remote_sha)" = "$pushed"
	check "The failing dispatch calls gh." test "$(cat "$GH_STUB_LOG")" = "$want"
	rm -f "$GH_STUB_FAIL"
	: >"$GH_STUB_LOG"
	check "The dispatch can be retried." run_dispatch
	check "The retried dispatch does not change the branch." test "$(remote_sha)" = "$pushed"
	check "The retried dispatch does not make a commit." \
		test "$(git -C "$repo" rev-parse HEAD)" = "$pushed"
	check "The retried dispatch starts CI on the branch." test "$(cat "$GH_STUB_LOG")" = "$want"
fi

# The workflow must run the dispatch in a job that depends on the push job and
# that does not push. Then a re-run of a failed dispatch does not push again.
job=""
for name in $(yq -r '.jobs | keys | .[]' "$workflow"); do
	if yq -r ".jobs.$name.steps[] | .run // \"\"" "$workflow" |
		grep -qx 'scripts/vendor-hash-dispatch.sh'; then
		job=$name
	fi
done
if [ -z "$job" ]; then
	failure "No job runs the dispatch script."
else
	yq -r ".jobs.$job.steps[] | .run // \"\"" "$workflow" >"$work/dispatch-steps"
	check "The dispatch job depends on the push job." \
		test "$(yq -r ".jobs.$job.needs" "$workflow")" = push
	check "The dispatch job does not commit or push." \
		not grep -qE 'commit|push' "$work/dispatch-steps"
	check "The dispatch job can start a workflow." \
		test "$(yq -r ".jobs.$job.permissions.actions // \"none\"" "$workflow")" = write
	check "The dispatch job cannot write to the repository contents." \
		not test "$(yq -r ".jobs.$job.permissions.contents // \"none\"" "$workflow")" = write
fi

if [ "$failures" -ne 0 ]; then
	echo "$failures test(s) failed." >&2
	exit 1
fi
echo "All tests passed."
