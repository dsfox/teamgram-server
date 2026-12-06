#!/usr/bin/env bash
# Stops the services runall-docker.sh started, when the container is asked to
# stop (#320). They run in the background and never heard docker's SIGTERM, so
# every deploy killed all eleven at once, 10 s later, mid-request. Each one
# catches SIGTERM itself (marmota commands.Run) and calls Destroy().
#
# Reverse start order: the gateway first, so no new request comes in and the
# phones start reconnecting; idgen last, since everything above asks it for
# ids. Each gets 10 s; one that outlives them is killed and said so.
set -u
for name in gnetway session bff sync msg biz media dfs authsession status idgen; do
  if ! pkill -TERM -x "$name"; then
    echo "ice9 stop: $name was not running"
    continue
  fi
  waited=0
  while pgrep -x "$name" >/dev/null && [ "$waited" -lt 100 ]; do
    sleep 0.1
    waited=$((waited + 1))
  done
  if pgrep -x "$name" >/dev/null; then
    pkill -KILL -x "$name"
    echo "ice9 stop: $name killed, still running after 10 s"
  else
    echo "ice9 stop: $name exited after $((waited / 10)).$((waited % 10)) s"
  fi
done
exit 0
