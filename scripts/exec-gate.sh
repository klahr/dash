#!/bin/sh
# exec-gate.sh BINARY ARG... runs BINARY, but lets only one binary at a time
# (across everything that uses the same gate) wait for macOS to start it.
# On macOS scripts/check.sh runs every package's test binary with it, as
#
#   go test -exec "/bin/sh scripts/exec-gate.sh" ...
#
# On macOS, syspolicyd checks each new binary before it starts, one at a
# time for the whole machine. When go test starts many at once, they all
# wait in that queue, and check.sh's watchdog kills each one that has waited
# 2 minutes, however much of that was queueing. Through the gate a binary
# only reaches exec once the one before it has started (or ended), so its
# wait is its own check. The gate is $GOTMPDIR/exec-gate, a directory: mkdir
# is atomic.
#
# The binary keeps this script's pid (exec), so go test's timeout and
# check.sh's watchdog kill the test binary itself. A helper in the
# background opens the gate once that pid runs the binary and has left exec
# (it uses CPU or 1 MB of memory, as the watchdog tells), or is gone.
set -eu
gate=${GOTMPDIR:?}/exec-gate
while ! mkdir "$gate" 2>/dev/null; do
	sleep 0.2
done
pid=$$
bin=$1
(
	while ps -o rss=,time=,command= -p "$pid" 2>/dev/null | awk -v bin="$bin" '
		$3 != bin || ($1 < 1024 && $2 ~ /^0:00\.0/) { waiting = 1 }
		END { exit !waiting }'; do
		sleep 0.2
	done
	rmdir "$gate"
) </dev/null >/dev/null 2>&1 &
exec "$@"
