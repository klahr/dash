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
#
# Set DASH_TEST_PARALLEL (say 4) to change how many packages go test runs at
# once: half the CPUs on macOS, one per CPU elsewhere.
#
# Set DASH_TEST_DEADLINE (say 35m) to change when, on macOS, the run stops
# waiting for test binaries that macOS won't start: 16m after it began.
# Keep it 4 minutes below the project's Test time limit: the browser tests,
# which run last on macOS, start until then and get 3 minutes more to end.
set -eu
cd "$(dirname "$0")/.."
started=$(date +%s)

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
# How many packages go test builds and runs at once: one per CPU by
# default. On macOS each new test binary waits for an XProtect scan before
# it starts, one scan at a time for the whole machine, and that wait counts
# against the package's timeout. With other worktrees testing at the same
# time, the queue grew to minutes: packages with sub-second tests took 4
# minutes, and 10 started together were killed at the limit. Half the CPUs
# keeps fewer binaries waiting in that queue and leaves CPU for the
# end-to-end tests. DASH_TEST_PARALLEL overrides it.
#
# On macOS go test also keeps its test binaries (-work) until this script
# removes $GOTMPDIR at the end. It normally deletes each one as soon as its
# package passes, which can be while syspolicyd is still scanning it in the
# background. syspolicyd then crashes (a segfault reading the file's Mach-O
# header, in Security::Universal::architecture), and every new program the
# machine starts waits at exec until it is back.
parallel=
work=
if [ "$(uname -s)" = Darwin ]; then
	parallel=$(($(sysctl -n hw.ncpu) / 2))
	if [ "$parallel" -lt 2 ]; then parallel=2; fi
	work=-work
fi
parallel=${DASH_TEST_PARALLEL:-$parallel}
p=
if [ -n "$parallel" ]; then p=-p=$parallel; fi
# When every test binary waits at exec (see watch_exec), each is killed
# after 2 minutes, one at a time (see run_tests): 65 packages take far longer than the
# Test time limit, and Dash then kills the run with no reason given. So on
# macOS the run gives up at this point, once binaries are stuck, and fails
# with the reason. DASH_TEST_DEADLINE overrides it (minutes, "16m").
deadline_min=${DASH_TEST_DEADLINE:-16m}
deadline_min=${deadline_min%m}
case "$deadline_min" in
'' | *[!0-9]*)
	echo "DASH_TEST_DEADLINE must be whole minutes, like 16m"
	exit 1
	;;
esac
deadline=$((started + deadline_min * 60))
short=
if [ "${DASH_CHECK_SHORT:-}" = 1 ]; then short=-short; fi
# The tests' log output can bury a failing test's name, so the failures are
# listed again at the end. sh has no pipefail: go test's status goes
# through a file.
out=$(mktemp)
status=$(mktemp)
stuck=$(mktemp)
gaveup=$(mktemp)
left=$(mktemp)
# go test builds its test binaries in here, so the watchdog below knows
# which processes are this run's.
gotmp=$(mktemp -d)
GOTMPDIR=$gotmp
# Git Bash's mktemp gives C:/Users/..., with forward slashes. Go would pass
# that on to the tests, whose t.TempDir() then mixes / and \, while the code
# under test returns the cleaned, all-backslash path. Give Go the native one.
case "$(uname -s)" in
MINGW* | MSYS* | CYGWIN*)
	if command -v cygpath >/dev/null 2>&1; then GOTMPDIR=$(cygpath -w "$gotmp"); fi
	;;
esac
export GOTMPDIR
# On macOS cmd/dash builds the dash and fake claude its end-to-end tests
# start in here too (see buildDash), and leaves them: the watchdog then sees
# them, and none is deleted while syspolicyd still scans it (see -work).
if [ "$(uname -s)" = Darwin ]; then
	DASH_TEST_BIN_DIR=$GOTMPDIR
	export DASH_TEST_BIN_DIR
fi
trap 'rm -rf "$out" "$status" "$stuck" "$gaveup" "$left" "$gotmp"' EXIT

# On macOS, syspolicyd checks each new test binary before it starts: it asks
# Apple's notarization service over the network, one request at a time for
# the whole machine. When it crashes, or those requests stall (they time out
# after about a minute each, and every new program waits behind them), the
# binaries it was checking don't start: they wait at exec, before Go's
# runtime, until go test kills them 1m after -timeout, and print no stack.
# That outlasts the Test time limit. So this kills a test binary that is
# still at exec (no CPU used, under 1 MB in memory) after 2 minutes, and the
# packages it held are run once more below, once new programs start again.
# While launchd holds back a crashed syspolicyd (see syspolicyd_down) it
# kills them after 40 seconds instead: none will start in time, and the run
# should fail with the reason rather than at the Test time limit.
# A healthy check takes seconds.
#
# The dash and claude that cmd/dash's tests build (in $GOTMPDIR/dash-e2e-*)
# are checked the same way. They get 4 minutes: they don't go through
# exec-gate.sh, so each can wait behind the other and one test binary. That
# is less than the 5 minutes warmUp gives them. Killing one fails the tests
# that need it, and cmd/dash counts as a package that was held.
#
# watch_exec GOTEST watches the go test process GOTEST. Past the deadline,
# while binaries are stuck at exec, it stops it and every test binary it
# started, and notes that in $gaveup: the rest would wait just the same. The
# packages it kills then count as held too ($stuck): they didn't fail.
watch_exec() {
	gotest=$1
	seen= # pid:checks for each binary found at exec so far
	told= # set once syspolicyd_down has said why
	while sleep 20 >/dev/null 2>&1; do
		now=
		limit=6
		down= # set when syspolicyd is down
		waiting= # set when a binary has been at exec for 40s or more
		for pid in $(ps -A -o pid=,rss=,time=,command= | awk -v dir="$GOTMPDIR/" '
			index($4, dir) == 1 && $4 ~ /(\.test|\/dash-e2e-[^\/]*\/(dash|fakebin\/claude))$/ && $2 < 1024 && $3 ~ /^0:00\.0/ { print $1 }'); do
			n=$(printf '%s\n' $seen | awk -F : -v p="$pid" '$1 == p { n = $2 } END { print n + 1 }')
			now="$now $pid:$n"
			if [ "$n" -ge 2 ] && [ -z "$down" ] && syspolicyd_down >/dev/null; then
				down=1
				if [ -z "$told" ]; then syspolicyd_down; told=1; fi
			fi
			if [ "$n" -ge 2 ]; then waiting=1; fi
			bin=$(ps -o command= -p "$pid" | awk '{ print $1 }')
			case "$bin" in
			*/dash-e2e-*) pkg=dash limit=12 ;;
			*) pkg=$(basename "$bin" .test) limit=6 ;;
			esac
			if [ -n "$down" ]; then limit=2; fi
			if [ "$n" -ge "$limit" ]; then
				kill -0 "$pid" 2>/dev/null || continue
				# Noted before the kill: when this is the last package, go
				# test ends at once, and run_tests then stops this watchdog.
				echo "$pkg" >>"$stuck"
				echo "== check.sh: $(basename "$bin") never started (stuck at exec for $((n * 20))s, macOS's syspolicyd); killed it"
				kill -KILL "$pid" 2>/dev/null || true
			fi
		done
		seen=$now
		if [ "$(date +%s)" -ge "$deadline" ] && { [ -n "$waiting" ] || [ -s "$stuck" ]; }; then
			echo "== check.sh: macOS still holds test binaries at exec after ${deadline_min}m; stopping go test before the Test time limit (DASH_TEST_DEADLINE)"
			echo 1 >"$gaveup"
			# Noted before go test is stopped: run_tests returns once it ends.
			ps -A -o command= | awk -v dir="$GOTMPDIR/" '
				index($1, dir) != 1 { next }
				$1 ~ /\/dash-e2e-[^\/]*\/(dash|fakebin\/claude)$/ { print "dash"; next }
				$1 ~ /\.test$/ { sub(/.*\//, "", $1); sub(/\.test$/, "", $1); print $1 }' >>"$stuck"
			trap '' TERM # run_tests stops this once go test ends: kill them all first
			kill -TERM "$gotest" 2>/dev/null || true
			for pid in $(ps -A -o pid=,command= | awk -v dir="$GOTMPDIR/" 'index($2, dir) == 1 && $2 ~ /(\.test|\/dash-e2e-[^\/]*\/(dash|fakebin\/claude))$/ { print $1 }'); do
				kill -KILL "$pid" 2>/dev/null || true
			done
			return
		fi
	done
}

# syspolicyd_down succeeds when launchd holds back syspolicyd's restart
# after a crash ("spawn scheduled"; when idle it may just not be running),
# and prints why. syspolicyd keeps crashing (a segfault in
# Security::Universal::architecture when a file it checks is gone), and
# after each quick crash launchd waits longer to start it again: up to 20
# minutes ("minimum runtime = 1200") once it has crashed many times in a
# row. Until it is back, no new program starts on the Mac, signed or not,
# so neither waiting nor running the packages again fits in the Test time
# limit. Any user may run launchctl print.
syspolicyd_down() {
	info=$(launchctl print system/com.apple.security.syspolicy 2>/dev/null) || return 1
	printf '%s\n' "$info" | grep -q '^[[:space:]]*state = spawn scheduled$' || return 1
	crashes=$(printf '%s\n' "$info" | awk -F ' = ' '$1 ~ /successive crashes$/ { print $2 }')
	delay=$(printf '%s\n' "$info" | awk -F ' = ' '$1 ~ /^[[:space:]]*minimum runtime$/ { print $2 }')
	echo "== check.sh: macOS's syspolicyd isn't running: it crashed ${crashes:-?} times in a row, and launchd waits up to ${delay:-?}s to start it again. Until then no new program starts on this Mac. See CONTRIBUTING.md (syspolicyd)."
}

# wait_exec waits, for up to 5 minutes, until macOS starts a new program
# again: it builds a small one that no check has seen and runs it. Running
# the stuck packages again straight away would only queue them behind the
# same stalled checks. It fails at once while launchd holds syspolicyd
# back: that can last 20 minutes.
# It also fails once the deadline has passed: the packages would not finish
# before the Test time limit.
wait_exec() {
	if syspolicyd_down >/dev/null; then return 1; fi
	waited=0
	probe=$GOTMPDIR/probe
	mkdir -p "$probe"
	printf 'package main\n\nvar id string\n\nfunc main() { println(id) }\n' >"$probe/main.go"
	while [ "$waited" -lt 300 ]; do
		if [ "$(date +%s)" -ge "$deadline" ]; then return 1; fi
		go build -o "$probe/probe" -ldflags "-X main.id=$$-$waited-$(date +%s)" "$probe/main.go" || return 0
		"$probe/probe" >/dev/null 2>&1 &
		pid=$!
		i=0
		while [ "$i" -lt 30 ] && kill -0 "$pid" 2>/dev/null; do
			sleep 2
			i=$((i + 1))
		done
		if kill -0 "$pid" 2>/dev/null; then
			kill -KILL "$pid" 2>/dev/null || true
			wait "$pid" 2>/dev/null || true
			waited=$((waited + i * 2))
			echo "== check.sh: macOS still doesn't start new programs (waited ${waited}s)"
		else
			wait "$pid" 2>/dev/null || true
			return 0
		fi
	done
}

# run_tests PACKAGE... runs go test and writes its exit status to $status.
# On macOS go test runs in the background, so the watchdog can stop it.
#
# On macOS every run also starts its test binaries through exec-gate.sh,
# which lets one binary at a time wait at exec. syspolicyd checks one binary
# at a time anyway, so this costs no speed; the tests still run side by side
# once started. Without it, go test puts -p binaries at exec together. When
# each check takes a minute (a slow notarization request), the last of them
# waits several minutes behind the others, and the watchdog kills it for
# time spent in that queue: one run had 42 packages killed that way, then
# ran them again, and hit the Test time limit. Through the gate a binary's
# wait at exec is its own check only, and when no new program starts at all,
# only the binary at the gate is killed every 2 minutes, not -p of them; the
# others start as soon as macOS does. -exec turns off go test's cache; a new
# worktree misses it anyway. /bin/sh runs the gate, so the script isn't
# checked too.
run_tests() {
	if [ "$(uname -s)" != Darwin ]; then
		if go test $nocache $p $work -timeout "$timeout" $short "$@" 2>&1; then
			echo 0 >"$status"
		else
			echo $? >"$status"
		fi
		return
	fi
	go test $nocache $p $work -exec="/bin/sh '$PWD/scripts/exec-gate.sh'" -timeout "$timeout" $short "$@" </dev/null 2>&1 &
	gotest=$!
	watch_exec "$gotest" </dev/null &
	watcher=$!
	if wait "$gotest"; then
		echo 0 >"$status"
	else
		echo $? >"$status"
	fi
	kill "$watcher" 2>/dev/null || true
}

# tests_failed succeeds when a test in $out failed for some other reason than
# a dash or claude the watchdog killed (warmUp's "run dash once: signal:
# killed"), or a test binary panicked.
tests_failed() {
	awk '
		/^--- FAIL: / { if (open) bad = 1; open = 1; next }
		/: run (dash|claude) once: signal: killed/ { open = 0 }
		/^FAIL/ { if (open) bad = 1; open = 0 }
		/^panic: / { bad = 1 }
		END { exit !(bad || open) }' "$out"
}

# only_held succeeds when every package that failed in $out is one the
# watchdog killed ($stuck), and no test failed. It sets rerun to those packages.
only_held() {
	rerun=
	for pkg in $(awk -F '\t' '$1 == "FAIL" && NF >= 2 { print $2 }' "$out" | sort -u); do
		grep -qx "$(basename "$pkg")" "$stuck" || return 1
		rerun="$rerun $pkg"
	done
	! tests_failed
}

# On macOS the browser tests have a step of their own, last (see below).
browser=${DASH_TEST_BROWSER:-}
if [ "$(uname -s)" = Darwin ]; then
	DASH_TEST_BROWSER=off
	export DASH_TEST_BROWSER
fi
run_tests ./... | tee "$out"
# held is set when the watchdog killed a binary that never started: a
# failing run then says how to keep syspolicyd from checking them at all.
held=
# unavailable is set when every failing package was held at exec, and can't
# run again because syspolicyd is down or the deadline has passed (also when
# the watchdog stopped go test at the deadline): the run
# then exits 75 (EX_TEMPFAIL), which tells Dash this Mac can't run the tests
# just now, so it tries again later rather than blaming the change
# (model.TestsUnavailableExit).
unavailable=
if [ -s "$stuck" ] || [ -s "$gaveup" ]; then held=1; fi
# When the only packages that failed are ones the watchdog killed, run
# those again: they never got to run their tests. A binary can be held again
# then, so this repeats while there is time: wait_exec fails past the deadline.
while [ "$(cat "$status")" != 0 ] && [ -s "$stuck" ] && [ ! -s "$gaveup" ]; do
	if ! only_held || [ -z "$rerun" ]; then break; fi
	# While syspolicyd is down, running them again would only get them
	# stuck again, past the Test time limit: stop now, and say why.
	if ! wait_exec; then
		unavailable=1
		{
			syspolicyd_down || echo "== check.sh: past the ${deadline_min}m deadline (DASH_TEST_DEADLINE); they would not finish before the Test time limit"
			echo "== check.sh: not running$rerun again: they would not start either"
		} | tee -a "$out"
		break
	fi
	echo "== go test again:$rerun"
	: >"$stuck"
	# go test would link the same bytes again, and syspolicyd can keep
	# holding a file it got stuck on while it lets others through. An
	# -X for a variable no package has changes only the build ID, so
	# each binary is a new file to it. buildDash links its binaries with
	# DASH_TEST_LDFLAGS for the same reason. Like the first run, this one
	# starts the test binaries through exec-gate.sh (see run_tests).
	DASH_TEST_LDFLAGS="-X=checksh.rerun=$$-$(date +%s)"
	export DASH_TEST_LDFLAGS
	run_tests "-ldflags=$DASH_TEST_LDFLAGS" $rerun | tee "$out"
done
# Stopped at the deadline, go test may not have printed any package as failed.
if [ -s "$gaveup" ] && only_held; then unavailable=1; fi
if [ "$(cat "$status")" != 0 ]; then
	echo "== go test failed:"
	grep -E -e '--- FAIL|^FAIL|^panic:|^== check\.sh:|^[[:space:]]+(running tests:|Test[^ ]* \([0-9])' "$out" || true
	if [ -n "$held" ]; then
		echo "== check.sh: macOS's syspolicyd held test binaries back at exec. Programs started by one in System Settings → Privacy & Security → Developer Tools skip that check: add the terminal, or the Dash runner's dash binary. See CONTRIBUTING.md (syspolicyd)."
	fi
	if [ -n "$unavailable" ]; then
		echo "== check.sh: no test was seen to fail, but some could not run: exiting 75 (this Mac can't run tests just now). Dash tries again later."
		exit 75
	fi
	exit 1
fi

if command -v node >/dev/null 2>&1; then
	echo "== node --check"
	for f in web/static/*.js web/static/app/*.js scripts/landing-shots/*.mjs scripts/tutorials/*.mjs scripts/tutorials/lib/*.mjs; do
		node --check "$f"
	done
fi

# browser_tests runs cmd/dash's browser tests by themselves. On a Mac they
# take 7 minutes with nothing beside them; beside the other packages, or
# another task's browser tests, they starve, fail and pass go test's limit.
# So they run after the rest, for one checkout at a time on this Mac (a lock
# in the user's temporary folder), and no test starts past the deadline.
# The ones left out, for want of time, of Chrome, or because syspolicyd held
# the binaries, don't fail the run: it says how many. The order is shuffled,
# so it isn't always the same tests that are left out.
#
# The lock is on file descriptor 9, which the tests don't inherit: it goes
# with this script, however that ends.
browser_tests() {
	echo "== browser tests"
	lock=$(getconf DARWIN_USER_TEMP_DIR)dash-browser-tests.lock
	exec 9>>"$lock"
	wait_s=$((deadline - $(date +%s)))
	if [ "$wait_s" -lt 0 ]; then wait_s=0; fi
	locked=0
	lockf -s -t 0 9 2>/dev/null || locked=$?
	if [ "$locked" = 75 ]; then # EX_TEMPFAIL: held
		echo "== check.sh: waiting for another checkout's browser tests"
		locked=0
		lockf -s -t "$wait_s" 9 || locked=$?
	fi
	case "$locked" in
	0) ;;
	75)
		echo "== check.sh: the browser tests did not run: another checkout's ran until the ${deadline_min}m deadline (DASH_TEST_DEADLINE). $browser_hint"
		return
		;;
	*) echo "== check.sh: this Mac's lockf can't lock (exit $locked); running the browser tests without waiting for other checkouts'" ;;
	esac
	if [ "$(date +%s)" -ge "$deadline" ]; then
		echo "== check.sh: the browser tests did not run: no time left before the ${deadline_min}m deadline (DASH_TEST_DEADLINE). $browser_hint"
		return
	fi
	: >"$stuck"
	: >"$gaveup"
	DASH_TEST_BROWSER=$browser
	DASH_TEST_BROWSER_UNTIL=$deadline
	DASH_TEST_BROWSER_LEFT=$left
	export DASH_TEST_BROWSER_UNTIL DASH_TEST_BROWSER_LEFT
	timeout=$((deadline + 180 - $(date +%s)))s
	run_tests -run '^TestBrowser' -shuffle=on ./cmd/dash 9>&- | tee "$out"
	if [ "$(cat "$status")" != 0 ]; then
		if { [ -s "$stuck" ] || [ -s "$gaveup" ]; } && only_held; then
			echo "== check.sh: the browser tests did not run: macOS's syspolicyd held their binaries at exec. See CONTRIBUTING.md (syspolicyd). $browser_hint"
			return
		fi
		if browser_again; then return; fi
		echo "== browser tests failed:"
		grep -E -e '--- FAIL|^FAIL|^panic:|^== check\.sh:|^[[:space:]]+(running tests:|Test[^ ]* \([0-9])' "$out" || true
		exit 1
	fi
	browser_left
}

# browser_left says how many browser tests were left out, if any.
browser_left() {
	if [ -s "$left" ]; then
		echo "== check.sh: $(wc -l <"$left" | tr -d ' ') browser tests did not run: no Chrome, or no time left before the ${deadline_min}m deadline (DASH_TEST_DEADLINE). $browser_hint"
	fi
}

# browser_again runs the browser tests that failed in $out once more, one at
# a time, and succeeds when they pass: while other tasks load the Mac, a
# click can miss its deadline in a test that works. It names them, so a flaky
# test still shows. More than 5 failures, a panic (a timeout) or no time left
# is a failure as it stands.
browser_again() {
	if grep -q '^panic: ' "$out"; then return 1; fi
	failed=$(sed -n 's/^--- FAIL: \([^ ]*\) .*/\1/p' "$out" | sort -u)
	count=$(printf '%s\n' "$failed" | grep -c . || true)
	if [ "$count" -eq 0 ] || [ "$count" -gt 5 ] || [ "$(date +%s)" -ge $((deadline + 60)) ]; then return 1; fi
	names=$(printf '%s\n' "$failed" | paste -s -d '|' -)
	echo "== browser tests again, one at a time: $names"
	: >"$stuck"
	: >"$gaveup"
	unset DASH_TEST_BROWSER_UNTIL # one left out now would count as passed
	DASH_TEST_BROWSERS=1
	export DASH_TEST_BROWSERS
	timeout=$((deadline + 180 - $(date +%s)))s
	run_tests -run "^($names)\$" ./cmd/dash 9>&- | tee "$out"
	if [ "$(cat "$status")" != 0 ]; then return 1; fi
	browser_left
	echo "== check.sh: flaky browser tests, failed once and then passed: $names"
}
browser_hint="Run them with: go test -run Browser ./cmd/dash"
if [ "$(uname -s)" = Darwin ] && [ -z "$short" ] && [ "$browser" != off ]; then
	browser_tests
fi

echo "All checks passed."
