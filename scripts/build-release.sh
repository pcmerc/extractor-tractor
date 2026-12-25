#!/usr/bin/env bash
# Builds the program for every platform into dist/, with checksums.
# Usage: scripts/build-release.sh v1.2.3
set -euo pipefail
cd "$(dirname "$0")/.."
version=$1
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "not a version: $version" >&2; exit 2; }

rm -rf dist
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir dist

build() {
	local os=$1 arch=$2 name=extractor-tractor-$version-$1-$2 program=extractor-tractor
	[[ $os == windows ]] && program+=.exe
	mkdir "$work/$name"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" \
		-o "$work/$name/$program" ./cmd/extractor-tractor
	GOOS=$os GOARCH=$arch scripts/licenses.sh "$work/$name/licenses"
	cp README.md "$work/$name/"
	if [[ $os == windows ]]; then
		(cd "$work" && zip -qr "$OLDPWD/dist/$name.zip" "$name")
	else
		tar -C "$work" --owner=0 --group=0 -czf "dist/$name.tar.gz" "$name"
	fi
	echo "$name"
}
build linux amd64
build linux arm64
build darwin arm64
build darwin amd64
build windows amd64
(cd dist && sha256sum -- * >SHA256SUMS)
