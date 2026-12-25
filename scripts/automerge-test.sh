#!/usr/bin/env bash
# Checks the rules in automerge.sh against a stand-in for GitHub.
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/automerge.sh
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
sha=1111111111111111111111111111111111111111

# Answers from files, applies --jq like the real one, and logs changes.
cat >"$dir/gh" <<'GH'
#!/usr/bin/env bash
set -euo pipefail
path= filter=. method=GET sent=()
shift # "api"
while (($#)); do
	case $1 in
	--paginate) ;;
	--jq) filter=$2; shift ;;
	-X) method=$2; shift ;;
	-f) sent+=("$2"); shift ;;
	*) path=$1 ;;
	esac
	shift
done
if [[ $method != GET ]]; then
	echo "$method $path ${sent[*]}" >>"$FAKE/changes"
	echo '{"message": "done"}' | jq -r "$filter"
	exit
fi
case $path in
*/commits/*/pulls) jq -s . "$FAKE/pr" ;;
*/files*) cat "$FAKE/files" ;;
*/reviews*) cat "$FAKE/reviews" ;;
*/pulls/*/commits*) cat "$FAKE/commits" ;;
*/runs*) cat "$FAKE/runs" ;;
*/pulls/*) cat "$FAKE/pr" ;;
esac | jq -r "$filter"
GH
chmod +x "$dir/gh"

failed=0
# check NAME merge|skip [FILE JQ-CHANGE]...: starts from a pull request that
# qualifies and applies the changes.
check() {
	local name=$1 want=$2 got=skip
	shift 2
	rm -f "$dir/changes"
	cat >"$dir/pr" <<JSON
{"number": 7, "state": "open", "draft": false, "title": "feat: \$(touch $dir/pwned)", "user": {"login": "someone"},
 "labels": [{"name": "automerge"}], "base": {"ref": "main"}, "head": {"sha": "$sha", "repo": {"full_name": "o/r"}}}
JSON
	echo '[{"filename": "README.md"}]' >"$dir/files"
	echo '[]' >"$dir/reviews"
	echo '{"workflow_runs": [{"event": "pull_request", "run_number": 1, "status": "completed", "conclusion": "success"}]}' >"$dir/runs"
	cat >"$dir/commits" <<'JSON'
[{"author": {"login": "dependabot[bot]"}, "commit": {"verification": {"verified": true}, "message": "x\n  update-type: version-update:semver-minor\n"}}]
JSON
	while (($#)); do
		jq "$2" "$dir/$1" >"$dir/new"
		mv "$dir/new" "$dir/$1"
		shift 2
	done
	FAKE=$dir PATH=$dir:$PATH REPO=o/r BASE=main HEAD_SHA=$sha "$script" >"$dir/log" 2>&1 || { echo "$name: failed: $(<"$dir/log")"; failed=1; }
	if grep -q "PUT repos/o/r/pulls/7/merge .*sha=$sha" "$dir/changes" 2>/dev/null && grep -q "release.yml/dispatches" "$dir/changes"; then got=merge; fi
	[[ $got == "$want" ]] || { echo "$name: got $got, want $want: $(<"$dir/log")"; failed=1; }
}
bot='.user.login = "dependabot[bot]" | .labels = []'

check "labelled" merge
check "no label" skip pr '.labels = []'
check "draft" skip pr '.draft = true'
check "from a fork" skip pr '.head.repo.full_name = "evil/r"'
check "fork was deleted" skip pr '.head.repo = null'
check "other base" skip pr '.base.ref = "dev"'
check "newer commit" skip pr '.head.sha = "2222"'
check "closed" skip pr '.state = "closed"'
check "CI failed" skip runs '.workflow_runs[0].conclusion = "failure"'
check "CI running again" skip runs '.workflow_runs += [{"event": "pull_request", "run_number": 2, "status": "in_progress", "conclusion": null}]'
check "CI never ran" skip runs '.workflow_runs = []'
check "changes requested" skip reviews '[{"user": {"login": "a"}, "state": "CHANGES_REQUESTED"}, {"user": {"login": "a"}, "state": "COMMENTED"}]'
check "approved after changes" merge reviews '[{"user": {"login": "a"}, "state": "CHANGES_REQUESTED"}, {"user": {"login": "a"}, "state": "APPROVED"}]'
check "changes a workflow" skip files '. += [{"filename": ".github/workflows/ci.yml"}]'
check "moves a workflow away" skip files '. += [{"filename": "x", "previous_filename": ".github/workflows/ci.yml"}]'
check "changes this script" skip files '. += [{"filename": "scripts/automerge.sh"}]'
check "Dependabot minor" merge pr "$bot"
check "Dependabot major" skip pr "$bot" commits '.[0].commit.message |= sub("minor"; "major")'
check "Dependabot, one major" skip pr "$bot" commits '.[0].commit.message += "  update-type: version-update:semver-major\n"'
check "Dependabot, unknown kind" skip pr "$bot" commits '.[0].commit.message = "x"'
check "Dependabot, foreign commit" skip pr "$bot" commits '. += [{"author": {"login": "someone"}, "commit": {"verification": {"verified": true}, "message": "x"}}]'
check "Dependabot, unsigned" skip pr "$bot" commits '.[0].commit.verification.verified = false'
[[ ! -e $dir/pwned ]] || { echo "a title was executed"; failed=1; }
exit $failed
