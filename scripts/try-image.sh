#!/usr/bin/env bash
# Checks that a freshly built image works, under the restrictions that
# compose.yaml applies. Usage: scripts/try-image.sh IMAGE web|engine
set -euo pipefail
image=$1 target=$2
strict=(--read-only --cap-drop ALL --security-opt no-new-privileges --pids-limit 512)

work=$(mktemp -d)
cleanup() { rm -rf "$work"; }
trap cleanup EXIT

if [[ $target == web ]]; then
	head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$work/token"
	chmod 755 "$work"
	id=$(docker run -d --rm "${strict[@]}" --tmpfs /data:uid=65532,mode=700 -v "$work:/token:ro" "$image" \
		serve -addr=0.0.0.0:8080 -registration=open -backend=http://127.0.0.1:1 -backend-token-file=/token/token)
	trap 'docker logs "$id"; docker kill "$id" >/dev/null; cleanup' EXIT
	for _ in {1..20}; do
		sleep 1
		if docker exec "$id" extractor-tractor health; then exit 0; fi
	done
	echo "the web application did not start" >&2
	exit 1
fi

# The whole engine, on five seconds of music, without any network.
run=(docker run --rm "${strict[@]}" --user "$(id -u):$(id -g)" --network none --tmpfs /tmp -v "$work:/music")
"${run[@]}" --entrypoint ffmpeg "$image" -v error \
	-f lavfi -i "aevalsrc='0.3*sin(2*PI*110*t)*exp(-4*mod(t,0.5))+0.1*sin(2*PI*440*t):d=5:s=44100'" /music/song.wav
"${run[@]}" "$image" doctor
for model in 6stem 4stem 4stem-hq; do
	"${run[@]}" "$image" separate -model="$model" -format=mp3 -o="/music/$model" /music/song.wav
	[[ -s "$work/$model/song - stems/vocals.mp3" ]]
done
