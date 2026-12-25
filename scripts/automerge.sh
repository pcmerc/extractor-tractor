#!/usr/bin/env bash
# Merges the open pull request whose newest commit is $HEAD_SHA, if it
# qualifies. Everything read from the pull request is data chosen by its author
# and is never executed.
set -euo pipefail
: "${REPO:?}" "${BASE:?}" "${HEAD_SHA:?}"

skip() {
	echo "Not merging: $*"
	exit 0
}

number=$(gh api "repos/$REPO/commits/$HEAD_SHA/pulls" \
	--jq "[.[] | select(.state == \"open\" and .head.sha == \"$HEAD_SHA\")][0].number // empty")
[[ $number =~ ^[0-9]+$ ]] || skip "no open pull request ends at $HEAD_SHA"
pr=$(gh api "repos/$REPO/pulls/$number")
get() { jq -r "$1" <<<"$pr"; }

[[ $(get .head.sha) == "$HEAD_SHA" ]] || skip "#$number has newer commits"
[[ $(get .base.ref) == "$BASE" ]] || skip "#$number is not for $BASE"
[[ $(get .draft) == false ]] || skip "#$number is a draft"
[[ $(get .head.repo.full_name) == "$REPO" ]] || skip "#$number comes from a fork"

# Workflows can reach every permission of this repository, so a person merges
# changes to them. This also covers the scripts that they run.
files=$(gh api --paginate "repos/$REPO/pulls/$number/files?per_page=100" --jq '.[] | .filename, .previous_filename // empty')
if grep -qE '^(\.github|scripts)/' <<<"$files"; then
	skip "#$number changes the automation itself"
fi

if [[ $(get '.user.login') == 'dependabot[bot]' ]]; then
	commits=$(gh api "repos/$REPO/pulls/$number/commits?per_page=100")
	jq -e 'all(.[]; .author.login == "dependabot[bot]" and .commit.verification.verified)' <<<"$commits" >/dev/null ||
		skip "#$number has commits that are not from Dependabot"
	updates=$(jq -r '.[].commit.message' <<<"$commits" | sed -n 's/^ *update-type: *//p')
	[[ -n $updates ]] || skip "#$number does not say what kind of update it is"
	if grep -qvE '^version-update:semver-(minor|patch)$' <<<"$updates"; then
		[[ $(get '[.labels[].name] | index("automerge") != null') == true ]] || skip "#$number is a major update"
	fi
else
	[[ $(get '[.labels[].name] | index("automerge") != null') == true ]] || skip "#$number has no automerge label"
fi

reviews=$(gh api "repos/$REPO/pulls/$number/reviews?per_page=100" \
	--jq '[group_by(.user.login)[] | map(select(.state != "COMMENTED")) | last | select(.state == "CHANGES_REQUESTED")] | length')
[[ $reviews == 0 ]] || skip "#$number has requested changes"

# CI must have passed for exactly this commit.
passed=$(gh api "repos/$REPO/actions/workflows/ci.yml/runs?head_sha=$HEAD_SHA&event=pull_request&per_page=20" \
	--jq '[.workflow_runs[] | select(.event == "pull_request")] | sort_by(.run_number) | last | .status == "completed" and .conclusion == "success"')
[[ $passed == true ]] || skip "CI has not passed for #$number yet"

# "sha" makes GitHub refuse if a commit arrived in the meantime.
title="$(get .title) (#$number)"
if ! gh api -X PUT "repos/$REPO/pulls/$number/merge" -f merge_method=squash -f sha="$HEAD_SHA" -f commit_title="$title" --jq .message; then
	skip "GitHub refused; it may have conflicts"
fi

# Merges made with a workflow's own token start no other workflow, except when
# asked directly.
gh api -X POST "repos/$REPO/actions/workflows/release.yml/dispatches" -f ref="$BASE"
echo "Merged #$number and started a release."
