#!/usr/bin/env bash
# Checks next-version.sh in a throw-away repository.
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/next-version.sh
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cd "$dir"
git init -q
git config user.name test
git config user.email test@example.com
git config commit.gpgsign false
git config tag.gpgsign false

failed=0
commit() { git commit -q --allow-empty "${@/#/-m}"; }
expect() {
	local got
	got=$("$script" "${@:2}")
	if [[ $got != "$1" ]]; then
		echo "after '$(git log -1 --format=%s)': got '$got', want '$1'" >&2
		failed=1
	fi
}

commit "Initial commit"
expect v0.1.0
git tag v0.1.0
expect ""
commit "docs: explain setup"
expect ""
commit "ci(release): faster"
expect ""
commit "fix: crash on empty files"
expect v0.1.1
commit "docs: more"
expect v0.1.1
commit "Update the thing"
expect v0.1.1
commit "feat(web): loop"
expect v0.2.0
commit "fix: loop"
expect v0.2.0
expect v0.1.1 patch
expect v1.0.0 major
commit "feat!: new API"
expect v0.2.0
git tag v1.4.2
git tag not-a-version
expect ""
commit "Feat: capital letters"
expect v1.5.0
commit "fix: details" "BREAKING CHANGE: other format"
expect v2.0.0
# shellcheck disable=SC2016 # must not expand
commit 'fix: $(touch pwned) `touch pwned`; touch pwned'
expect v2.0.0
[[ ! -e pwned ]] || { echo "a commit message was executed" >&2; failed=1; }
exit $failed
