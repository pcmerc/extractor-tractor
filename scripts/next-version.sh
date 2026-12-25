#!/usr/bin/env bash
# Prints the next version, such as v0.4.0, or nothing if there is nothing to
# release. The commits since the last version tag decide:
#
#   feat: ...                        next minor version
#   feat!: ... / BREAKING CHANGE:    next major version (minor before 1.0)
#   docs, chore, ci, test, style,
#   build, refactor                  no release
#   anything else                    next patch version
#
# An argument of patch, minor or major overrides this.
set -euo pipefail
bump=${1:-auto}

last=$(git describe --tags --abbrev=0 --match 'v[0-9]*.[0-9]*.[0-9]*' 2>/dev/null || true)
if [[ -z $last ]]; then
	echo v0.1.0
	exit
fi
if ! [[ $last =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
	echo "unexpected version tag: $last" >&2
	exit 1
fi
major=${BASH_REMATCH[1]} minor=${BASH_REMATCH[2]} patch=${BASH_REMATCH[3]}

if [[ $bump == auto ]]; then
	bump=none
	typed='^([a-zA-Z]+)(\([^)]*\))?(!)?:'
	while IFS= read -r commit; do
		subject=$(git log -1 --format=%s "$commit")
		type=other breaking=
		if [[ $subject =~ $typed ]]; then
			type=${BASH_REMATCH[1],,} breaking=${BASH_REMATCH[3]}
		fi
		if [[ -n $breaking ]] || git log -1 --format=%b "$commit" | grep -qE '^BREAKING[ -]CHANGE:'; then
			bump=major
			break
		fi
		case $type in
		feat) bump=minor ;;
		docs | chore | ci | test | style | build | refactor) ;;
		*) if [[ $bump == none ]]; then bump="patch"; fi ;;
		esac
	done < <(git log --no-merges --format=%H "$last..HEAD")
	if [[ $bump == major && $major == 0 ]]; then
		bump=minor
	fi
fi

case $bump in
none) ;;
patch) echo "v$major.$minor.$((patch + 1))" ;;
minor) echo "v$major.$((minor + 1)).0" ;;
major) echo "v$((major + 1)).0.0" ;;
*)
	echo "usage: $0 [auto|patch|minor|major]" >&2
	exit 2
	;;
esac
