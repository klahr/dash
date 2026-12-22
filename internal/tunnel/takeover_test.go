package tunnel

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// rawRunner is a runner's tunnel dialled by hand, reading (and so
// answering the hub's pings) until it closes; closed gets the close frame
// the hub sent (nil: none).
type rawRunner struct {
	ws     *websocket.Conn
	closed chan *websocket.CloseError
}

// dialRaw connects to th as the runner with creds, saying it runs on host,
// and waits until the hub has the new tunnel.
func (th testHub) dialRaw(t *testing.T, c Credentials, host string) *rawRunner {
	t.Helper()
	before := th.session(c.Name)
	hdr := http.Header{"Authorization": {"Bearer " + c.Token}, HostHeader: {host}}
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(th.srv.URL, "http")+"/runner/connect", hdr)
	if err != nil {
		t.Fatal(err)
	}
	r := &rawRunner{ws: ws, closed: make(chan *websocket.CloseError, 1)}
	go func() {
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				var ce *websocket.CloseError
				errors.As(err, &ce)
				r.closed <- ce
				return
			}
		}
	}()
	t.Cleanup(func() { ws.Close() })
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if s := th.session(c.Name); s != nil && s != before {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatal("the hub never took the tunnel")
		}
	}
}

// closeCode waits for the hub to close r's tunnel and returns the code it
// gave (0: none).
func (r *rawRunner) closeCode(t *testing.T) int {
	t.Helper()
	select {
	case ce := <-r.closed:
		if ce == nil {
			return 0
		}
		return ce.Code
	case <-time.After(10 * time.Second):
		t.Fatal("the hub didn't close the replaced tunnel")
		return 0
	}
}

// fakeClock is a hub clock tests move by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func (th testHub) takeovers(id string) int {
	th.mu.Lock()
	defer th.mu.Unlock()
	if d := th.dups[id]; d != nil {
		return len(d.recent)
	}
	return 0
}

// A runner reconnecting after its link died isn't a takeover: the old
// session is closed or long silent. Replacing a healthy one is, and its
// runner is told why.
func TestReconnectAfterDeadLinkIsNoTakeover(t *testing.T) {
	t.Parallel()
	th := newTestHub(t)
	c := th.register(t, "work")

	first := th.dialRaw(t, c, "box")
	// The link went quiet: no pong for longer than takeoverHeard.
	th.session("work").heard.Store(time.Now().Add(-2 * takeoverHeard).UnixNano())
	second := th.dialRaw(t, c, "box")
	if code := first.closeCode(t); code == CloseReplaced {
		t.Errorf("a dead link was closed as replaced")
	}
	if n := th.takeovers(c.ID); n != 0 {
		t.Errorf("a reconnect after a dead link counted as %d takeovers", n)
	}

	// The second is healthy: a third connection takes it over.
	th.dialRaw(t, c, "laptop")
	if code := second.closeCode(t); code != CloseReplaced {
		t.Errorf("replaced tunnel closed with %d, want %d", code, CloseReplaced)
	}
	if n := th.takeovers(c.ID); n != 1 {
		t.Errorf("takeovers = %d, want 1", n)
	}
	if rs := th.List(); rs[0].Duplicate != nil {
		t.Errorf("one takeover already warns: %+v", rs[0].Duplicate)
	}
}

// Takeovers of healthy tunnels, dupTakeovers of them within dupWindow, put
// the warning on the runner, naming both computers; it clears once quiet.
func TestRepeatedTakeoversWarnAndClear(t *testing.T) {
	t.Parallel()
	th := newTestHub(t)
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	th.now = clock.now
	c := th.register(t, "work")

	prev := th.dialRaw(t, c, "mac-mini")
	for i := range dupTakeovers {
		clock.add(time.Minute)
		host := []string{"laptop", "mac-mini"}[i%2]
		next := th.dialRaw(t, c, host)
		if code := prev.closeCode(t); code != CloseReplaced {
			t.Fatalf("takeover %d closed with %d", i+1, code)
		}
		if d := th.List()[0].Duplicate; (d != nil) != (i == dupTakeovers-1) {
			t.Fatalf("after %d takeovers: duplicate %+v", i+1, d)
		}
		prev = next
	}
	d := th.List()[0].Duplicate
	if d.Takeovers != dupTakeovers || !d.Last.Equal(clock.now()) || len(d.Peers) != 2 ||
		!strings.HasPrefix(d.Peers[0], "laptop (127.0.0.1)") || !strings.HasPrefix(d.Peers[1], "mac-mini (127.0.0.1)") {
		t.Errorf("duplicate = %+v", d)
	}

	clock.add(dupQuiet - time.Second)
	if th.List()[0].Duplicate == nil {
		t.Error("the warning cleared before the quiet period")
	}
	clock.add(time.Second)
	if d := th.List()[0].Duplicate; d != nil {
		t.Errorf("the warning stayed after the quiet period: %+v", d)
	}
}

// The window: takeovers spread out don't add up, and the warning is logged
// once per dupLogEvery, not on every takeover.
func TestTakeoverWindowAndLogLimit(t *testing.T) {
	h := &Hub{}
	t0 := time.Unix(1_800_000_000, 0)
	at := func(d time.Duration) (bool, bool) {
		h.mu.Lock()
		defer h.mu.Unlock()
		warn, _ := h.takeoverLocked("r1", "a", "b", t0.Add(d))
		return warn, h.duplicateLocked("r1", t0.Add(d)) != nil
	}
	for _, step := range []struct {
		at         time.Duration
		warn, dupl bool
	}{
		{0, false, false},
		{6 * time.Minute, false, false},
		{13 * time.Minute, false, false}, // the first fell out of the window
		{14 * time.Minute, true, true},   // three within ten minutes: logged
		{15 * time.Minute, false, true},  // still duplicated, not logged again
		{14*time.Minute + dupLogEvery, true, true},
	} {
		if warn, dupl := at(step.at); warn != step.warn || dupl != step.dupl {
			t.Errorf("at %v: warn %v duplicate %v, want %v %v", step.at, warn, dupl, step.warn, step.dupl)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range h.dups {
		d.timer.Stop()
	}
	// A quiet entry is forgotten at the next takeover of any runner.
	h.takeoverLocked("r2", "", "", t0.Add(3*time.Hour))
	if _, ok := h.dups["r1"]; ok || len(h.dups) != 1 {
		t.Errorf("quiet runner kept: %v", h.dups)
	}
}

// The runner whose tunnel was taken over learns why (ErrReplaced), and
// waits the slow backoff before connecting again.
func TestReplacedRunnerGetsTheReasonAndBacksOff(t *testing.T) {
	t.Parallel()
	th := newTestHub(t)
	c := th.register(t, "work")
	cl := &Client{Creds: c, Handler: runnerAPI(), Host: "mac-mini"}
	done := make(chan error, 1)
	go func() { done <- cl.serveOnce(context.Background()) }()
	th.waitOnline(t, "work")
	th.dialRaw(t, c, "laptop")
	select {
	case err := <-done:
		if !errors.Is(err, ErrReplaced) {
			t.Fatalf("serveOnce = %v, want ErrReplaced", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the replaced runner kept its tunnel")
	}

	// Its reconnect loop waits minutes, growing, and starts over after a
	// connection that lasted.
	clock := time.Unix(0, 0)
	var waits []time.Duration
	after := func(d time.Duration) <-chan time.Time {
		waits = append(waits, d)
		clock = clock.Add(d)
		ch := make(chan time.Time, 1)
		ch <- clock
		return ch
	}
	slow := &slowBackoff{is: isReplaced, min: 2 * time.Minute, max: 5 * time.Minute, steady: time.Hour}
	final := errors.New("final")
	calls := 0
	dial := func(context.Context) error {
		calls++
		switch calls {
		case 4:
			clock = clock.Add(2 * time.Hour) // a long, good connection
		case 6:
			return errors.New("dropped") // an ordinary drop: the fast backoff
		case 7:
			return final
		}
		return ErrReplaced
	}
	err := reconnectClock(context.Background(), "hub", time.Second, time.Minute, dial, func(err error) bool { return err == final }, slow, func() time.Time { return clock }, after)
	if err != final {
		t.Fatal(err)
	}
	want := []time.Duration{2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 2 * time.Minute, 4 * time.Minute, time.Second}
	if len(waits) != len(want) {
		t.Fatalf("waits = %v, want ceilings %v", waits, want)
	}
	for i, b := range want {
		if waits[i] < b/2 || waits[i] > b {
			t.Errorf("wait %d = %v, want in [%v, %v]", i+1, waits[i], b/2, b)
		}
	}
}

// An older runner (no code handling) sees a closed tunnel; a runner whose
// hub closes it without the code reconnects as before.
func TestPlainCloseIsNotReplaced(t *testing.T) {
	t.Parallel()
	th := newTestHub(t)
	c := th.register(t, "work")
	cl := &Client{Creds: c, Handler: runnerAPI()}
	done := make(chan error, 1)
	go func() { done <- cl.serveOnce(context.Background()) }()
	th.waitOnline(t, "work")
	th.session("work").Close()
	select {
	case err := <-done:
		if errors.Is(err, ErrReplaced) || !errors.Is(err, ErrSessionClosed) {
			t.Fatalf("serveOnce = %v, want ErrSessionClosed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the runner didn't notice the close")
	}
}

// peerOf trusts only what the proxy itself added to X-Forwarded-For, and
// only with TrustProxy; addresses and host names that aren't are dropped.
func TestPeerOf(t *testing.T) {
	t.Parallel()
	const forged = "6.6.6.6, 203.0.113.9" // the first entry is the client's
	for _, tc := range []struct {
		name       string
		trustProxy bool
		xff, host  string
		want       string
	}{
		{"last forwarded entry with TrustProxy", true, forged, "box", "box (203.0.113.9)"},
		{"header ignored without TrustProxy", false, forged, "box", "box (10.0.0.1)"},
		{"no header with TrustProxy", true, "", "box", "box (10.0.0.1)"},
		{"address that isn't an IP", true, "junk", "box", "box"},
		{"neither address nor host", true, "junk", "", ""},
		{"no host", false, "", "", "10.0.0.1"},
		{"host with a space and newline", false, "", "bad host\n", "10.0.0.1"},
		{"host with a trailing newline", false, "", "box\n", "10.0.0.1"},
		{"longest host", false, "", strings.Repeat("a", 63), strings.Repeat("a", 63) + " (10.0.0.1)"},
		{"host too long", false, "", strings.Repeat("a", 64), "10.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &http.Request{RemoteAddr: "10.0.0.1:5000", Header: http.Header{}}
			if tc.xff != "" {
				r.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.host != "" {
				r.Header.Set(HostHeader, tc.host)
			}
			if got := (&Hub{TrustProxy: tc.trustProxy}).peerOf(r); got != tc.want {
				t.Errorf("peerOf = %q, want %q", got, tc.want)
			}
		})
	}
}
