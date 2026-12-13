#!/usr/bin/env bash
# On the trusted Linux execution node only. Never accept a daemon or image from a request.
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
for lang in python node; do
  image=$(<"sandbox-images/$lang/image.lock")
  [[ $image =~ ^docker\.io/library/$lang@sha256:[0-9a-f]{64}$ ]] || { echo "invalid image lock: $lang" >&2; exit 1; }
  docker --host unix:///var/run/docker.sock image pull "$image"
  docker --host unix:///var/run/docker.sock image inspect "$image" --format '{{.Id}}'
done
