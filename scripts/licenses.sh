#!/bin/sh
# Collects the licences of all Go modules that end up in the program.
set -eu
out=$1
mkdir -p "$out"
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/extractor-tractor | sort -u |
	while read -r module dir; do
		name=$(echo "$module" | tr / _)
		found=
		for file in "$dir"/LICENSE* "$dir"/License* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE*; do
			[ -f "$file" ] || continue
			install -m 644 "$file" "$out/$name-$(basename "$file")"
			found=yes
		done
		[ -n "$found" ] || { echo "no licence found for $module" >&2; exit 1; }
	done
install -m 644 "$(go env GOROOT)/LICENSE" "$out/go-LICENSE"
install -m 644 internal/web/static/assets/fonts/LICENSE.txt "$out/barlow-font-LICENSE.txt"
install -m 644 internal/web/static/assets/vendor/LICENSE.txt "$out/signalsmith-stretch-LICENSE.txt"
