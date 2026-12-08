#!/bin/sh
# Runs CI's Go and JavaScript checks: gofmt, go vet, staticcheck, the tests
# and node --check. Use it as the Dash project's test command, so a task is
# checked in its worktree before Dash merges it:
#
#   ./scripts/check.sh
#
# Set DASH_CHECK_SHORT=1 to run `go test -short` (skips the end-to-end tests)
# and skip staticcheck. Dash sets it for the merge queue's run when the
# project's Tests at merge is Short; CI runs the full checks.
#
# Set DASH_TEST_TIMEOUT (say 25m) to change go test's limit per package:
# 15m, 30m on Windows. Keep it below the project's Test time limit.
set -eu
cd "$(dirname "$0")/.."

echo "== gofmt"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "These files need gofmt:"
	echo "$unformatted"
	exit 1
fi

echo "== go vet"
go vet ./...

if [ "${DASH_CHECK_SHORT:-}" = 1 ]; then
	echo "== staticcheck: skipped (DASH_CHECK_SHORT=1)"
else
	echo "== staticcheck"
	go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./... # the version CI pins
fi

echo "== go test"
# On Windows the test cache costs more than it saves: the tests run git
# thousands of times, each run logs a stat for every PATH entry and
# extension, and go re-checks every logged path (slowly, on Windows) before
# it trusts a cached result. That took over 20 minutes; running afresh takes 3.
nocache=
# go test's limit per package. It must end before Dash's Test time limit
# (20 minutes by default, 40 on Windows): then a package that hangs panics
# with every goroutine's stack, which names the stuck test, rather than the
# whole run being killed with no output (go test prints each package's
# result in order, so one stuck package holds back the rest). The full suite
# takes a few minutes; DASH_TEST_TIMEOUT overrides the limit.
timeout=15m
case "$(uname -s)" in
MINGW* | MSYS* | CYGWIN*)
	nocache=-count=1
	# internal/queue alone takes about 9 minutes on Windows, and longer
	# while the other packages run beside it.
	timeout=30m
	;;
esac
timeout=${DASH_TEST_TIMEOUT:-$timeout}
short=
if [ "${DASH_CHECK_SHORT:-}" = 1 ]; then short=-short; fi
# The tests' log output can bury a failing test's name, so the failures are
# listed again at the end. sh has no pipefail: go test's status goes
# through a file.
out=$(mktemp)
status=$(mktemp)
stuck=$(mktemp)
# go test builds its test binaries in here, so the watchdog below knows
# which processes are this run's.
GOTMPDIR=$(mktemp -d)
export GOTMPDIR
trap 'rm -rf "$out" "$status" "$stuck" "$GOTMPDIR"' EXIT

# On macOS, syspolicyd checks each new test binary before it starts, and it
# sometimes crashes while doing so (several at once makes it likelier). The
# binaries it was checking then never start: they wait at exec, before Go's
# runtime, until go test kills them 1m after -timeout, and print no stack.
# That outlasts the Test time limit. So this kills a test binary that is
# still at exec (no CPU used, under 1 MB in memory) after 2 minutes, and the
# packages it held are run once more below. A healthy check takes seconds.
watch_exec() {
	seen= # pid:checks for each binary found at exec so far
	while sleep 20 >/dev/null 2>&1; do
		now=
		for pid in $(ps -A -o pid=,rss=,time=,command= | awk -v dir="$GOTMPDIR/" '
			index($4, dir) == 1 && $4 ~ /\.test$/ && $2 < 1024 && $3 ~ /^0:00\.0/ { print $1 }'); do
			n=$(printf '%s\n' $seen | awk -F : -v p="$pid" '$1 == p { n = $2 } END { print n + 1 }')
			now="$now $pid:$n"
			if [ "$n" -ge 6 ]; then
				bin=$(ps -o command= -p "$pid" | awk '{ print $1 }')
				kill -KILL "$pid" 2>/dev/null || continue
				echo "== check.sh: $(basename "$bin") never started (stuck at exec for 2m, macOS's syspolicyd); killed it"
				basename "$bin" .test >>"$stuck"
			fi
		done
		seen=$now
	done
}

# run_tests PACKAGE... runs go test and writes its exit status to $status.
run_tests() {
	watcher=
	if [ "$(uname -s)" = Darwin ]; then
		watch_exec </dev/null &
		watcher=$!
	fi
	if go test $nocache -timeout "$timeout" $short "$@" 2>&1; then
		echo 0 >"$status"
	else
		echo $? >"$status"
	fi
	if [ -n "$watcher" ]; then kill "$watcher" 2>/dev/null || true; fi
}

run_tests ./... | tee "$out"
# When the only packages that failed are ones the watchdog killed, run
# those again: they never got to run their tests.
if [ "$(cat "$status")" != 0 ] && [ -s "$stuck" ]; then
	failed=$(awk -F '\t' '$1 == "FAIL" && NF >= 2 { print $2 }' "$out" | sort -u)
	rerun=
	for pkg in $failed; do
		if grep -qx "$(basename "$pkg")" "$stuck"; then
			rerun="$rerun $pkg"
		else
			rerun=
			break
		fi
	done
	if [ -n "$rerun" ]; then
		echo "== go test again:$rerun"
		: >"$stuck"
		run_tests $rerun | tee "$out"
	fi
fi
if [ "$(cat "$status")" != 0 ]; then
	echo "== go test failed:"
	grep -E -e '--- FAIL|^FAIL|^panic:|^== check\.sh:|^[[:space:]]+(running tests:|Test[^ ]* \([0-9])' "$out" || true
	exit 1
fi

if command -v node >/dev/null 2>&1; then
	echo "== node --check"
	for f in web/static/*.js web/static/app/*.js scripts/landing-shots/*.mjs scripts/tutorials/*.mjs scripts/tutorials/lib/*.mjs; do
		node --check "$f"
	done
fi

echo "All checks passed."
