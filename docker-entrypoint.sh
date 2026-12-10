#!/usr/bin/env bash
# Container entrypoint: start proxy + web server via restart.sh (ports, upstream
# etc. come from the environment: WEB_PORT, PROXY_PORT, PROXY_UPSTREAM, …), then
# stay in the foreground supervising them and streaming their logs.
set -uo pipefail
cd /app

# Writable dirs must belong to the runtime user. A named volume keeps whatever
# owner it was first populated with, so after a uid change (rebuilt image for
# another user, new Docker engine, restored volume…) the db becomes read-only.
# Re-own anything foreign — -xdev keeps it inside the volume, never touching
# bind-mounted host directories nested below.
uid="$(id -u)" gid="$(id -g)"
for d in /app/data /app/run; do
  prune=()
  while read -r mp; do   # mount points nested under $d (excluding $d itself)
    [[ "$mp" == "$d"/* ]] && prune+=(-path "$mp" -prune -o)
  done < <(awk '{print $5}' /proc/self/mountinfo)
  foreign=(find "$d" -xdev "${prune[@]}" \( ! -user "$uid" -o ! -group "$gid" \))
  if [[ -n "$("${foreign[@]}" -print -quit 2>/dev/null)" ]]; then
    echo "[entrypoint] fixing ownership of $d -> $uid:$gid"
    sudo -n "${foreign[@]}" -exec chown -h "$uid:$gid" {} +
  fi
done
[[ -w "$HOME" ]] || echo "[entrypoint] WARNING: HOME=$HOME is not writable by $(id -un)" >&2

./restart.sh --with-proxy || { echo "[entrypoint] restart.sh failed" >&2; exit 1; }

touch run/server.log run/proxy.log
tail -n 50 -F run/proxy.log run/server.log &

stop() {
  for f in run/server.pid run/proxy.pid; do
    [[ -f $f ]] && kill -TERM "$(cat "$f")" 2>/dev/null
  done
  exit 0
}
trap stop TERM INT

# Exit (so the restart policy kicks in) when either service is gone for >15s.
# The grace period lets `docker exec <ctr> /app/restart.sh` bounce a service
# in place without taking the container down.
alive() { [[ -f "$1" ]] && kill -0 "$(cat "$1")" 2>/dev/null; }
down=0
while true; do
  sleep 5 & wait $!
  if alive run/server.pid && alive run/proxy.pid; then
    down=0
  else
    down=$((down + 5))
    if (( down > 15 )); then
      echo "[entrypoint] service exited; stopping container" >&2
      exit 1
    fi
  fi
done
