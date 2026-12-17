#!/usr/bin/env bash
# Differential check of the static file server: builds the image of the working
# tree and the image of a git ref from the nginx era (default v0.3.5, the last
# one), runs both, and sends both the same requests (scripts/parity). Every
# difference is either listed there as accepted, with its reason, or fails the run.
#
#   scripts/parity.sh [git-ref]
#
# Needs docker, git and go. Ports 18080 (old) and 18081 (new) must be free.
set -euo pipefail

ref="${1:-v0.3.5}"
root="$(cd "$(dirname "$0")/.." && pwd)"
old_image="pubg-map:parity-old"
new_image="pubg-map:parity-new"

cleanup() {
	docker rm -f pubg-map-parity-old pubg-map-parity-new >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "== building $ref (old)"
git -C "$root" archive --format=tar "$ref" | docker build -q -f docker/Dockerfile -t "$old_image" - >/dev/null

echo "== building the working tree (new)"
docker build -q -f "$root/docker/Dockerfile" -t "$new_image" "$root" >/dev/null

cleanup
docker run -d --name pubg-map-parity-old -p 127.0.0.1:18080:8080 "$old_image" >/dev/null
docker run -d --name pubg-map-parity-new --read-only -p 127.0.0.1:18081:8080 "$new_image" >/dev/null

for port in 18080 18081; do
	for _ in $(seq 1 50); do
		curl -fsS -o /dev/null "http://127.0.0.1:$port/healthz" && break
		sleep 0.2
	done
done

cd "$root"
go run ./scripts/parity -old http://127.0.0.1:18080 -new http://127.0.0.1:18081 -tiles web/public/assets/tiles
