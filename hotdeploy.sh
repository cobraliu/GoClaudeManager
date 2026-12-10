#!/usr/bin/env bash
# Hot-deploy code changes into the RUNNING gocm container — no image rebuild,
# no container recreate. Builds the binaries + frontend with the Dockerfile's
# build stages (cached), copies them into the container, then bounces only the
# web server via restart.sh (proxy and Claude tmux panes keep running).
#
#   bash hotdeploy.sh            # web server only (default)
#   bash hotdeploy.sh --proxy    # also restart the anthropic proxy
#
# Note: files copied in live in the container's writable layer; a later
# `docker compose up` that recreates the container reverts to the image.
set -euo pipefail
cd "$(dirname "$0")"
CTR="${CTR:-gocm}"
OUT=.hot

docker ps --format '{{.Names}}' | grep -qx "$CTR" || { echo "container $CTR not running" >&2; exit 1; }

echo "==> building artifacts"
rm -rf "$OUT"
docker build --target artifacts --output "type=local,dest=$OUT" \
  ${APT_MIRROR:+--build-arg APT_MIRROR=$APT_MIRROR} .

echo "==> copying into $CTR"
docker exec "$CTR" sh -c 'rm -rf /app/frontend/dist.new && mkdir -p /app/frontend/dist.new'
docker cp "$OUT/dist/." "$CTR:/app/frontend/dist.new/"
for b in "$OUT"/bin/*; do
  # copy beside then rename: replacing a running executable in place fails (ETXTBSY)
  docker cp "$b" "$CTR:/app/bin/.$(basename "$b").new"
done
docker exec -u 0 "$CTR" sh -c '
  set -e
  cd /app
  for f in bin/.*.new; do mv -f "$f" "bin/$(basename "$f" .new | sed "s/^\.//")"; done
  rm -rf frontend/dist.old && mv frontend/dist frontend/dist.old && mv frontend/dist.new frontend/dist && rm -rf frontend/dist.old
  chown -R "$(stat -c %u:%g /app/bin)" bin frontend/dist
'

echo "==> restarting services"
if [[ "${1:-}" == "--proxy" ]]; then
  docker exec "$CTR" /app/restart.sh --with-proxy
else
  docker exec "$CTR" /app/restart.sh
fi
rm -rf "$OUT"
echo "==> done"
