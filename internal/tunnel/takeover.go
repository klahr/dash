package tunnel

import (
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Two runners with one token: two `dash runner`s using the same
// registration (one from the service, one started by hand, say) both
// connect as the same runner, and each connection makes the hub drop the
// other's. The data directory's lock (runnerctl.LockData) stops two on one
// directory; this catches the rest, on another directory or computer.
//
// A connection that replaces one of the same runner's that was still
// healthy (heard from within takeoverHeard, not closing) is a takeover: a
// runner reconnecting after its link died isn't, as the old link is gone or
// late with its pongs by then. The hub tells the replaced runner why
// (CloseReplaced), and a runner that knows the code waits minutes before it
// connects again. dupTakeovers takeovers within dupWindow mark the runner
// as duplicated: the Runners page shows Runner.Duplicate and the hub logs
// a warning (at most every dupLogEvery), until dupQuiet passes without one.

// HostHeader carries the runner's host name when it connects, so the hub
// can say which computers share a token. A runner too old to send it
// sends none.
const HostHeader = "X-Dash-Host"

const (
	// takeoverHeard: a tunnel heard from this recently is healthy. The hub
	// pings every pingEvery (20s) and the runner answers at once.
	takeoverHeard = 45 * time.Second
	dupTakeovers  = 3
	dupWindow     = 10 * time.Minute
	dupQuiet      = time.Hour
	dupLogEvery   = 30 * time.Minute
	// replacedText is the reason in the close frame (CloseReplaced).
	replacedText = "replaced by another runner with the same token"
)

// Duplicate says a runner's token is used by two runners at once: the hub
// keeps seeing one connection with it replace another that was healthy.
type Duplicate struct {
	Since     time.Time `json:"since"`     // when the hub noticed
	Last      time.Time `json:"last"`      // the latest takeover
	Takeovers int       `json:"takeovers"` // takeovers seen since Since
	// Peers are the two connections of the latest takeover, the new one
	// first: each its host name (if the runner says it) and address.
	Peers []string `json:"peers,omitempty"`
}

// dupState is the hub's memory of one runner's takeovers: in memory only,
// at most one per registered runner, dropped once quiet.
type dupState struct {
	recent []time.Time // takeovers within dupWindow, at most dupTakeovers
	dup    *Duplicate  // non-nil: marked as duplicated
	logged time.Time   // when the warning was last logged
	timer  *time.Timer // tells dashboards when the warning lapses
}

// quiet says whether nothing is left to remember at now.
func (d *dupState) quiet(now time.Time) bool {
	return (d.dup == nil || now.Sub(d.dup.Last) >= dupQuiet) &&
		(len(d.recent) == 0 || now.Sub(d.recent[len(d.recent)-1]) >= dupWindow)
}

// takeoverLocked records that a new connection (newPeer) of runner id
// replaced its healthy one (oldPeer) at now. warn says to log dup, the
// runner's Duplicate: it is duplicated, and that wasn't logged lately.
// h.mu must be held.
func (h *Hub) takeoverLocked(id, oldPeer, newPeer string, now time.Time) (warn bool, dup Duplicate) {
	if h.dups == nil {
		h.dups = map[string]*dupState{}
	}
	for k, d := range h.dups { // forget the quiet ones: the map stays small
		if d.quiet(now) {
			if d.timer != nil {
				d.timer.Stop()
			}
			delete(h.dups, k)
		}
	}
	d := h.dups[id]
	if d == nil {
		d = &dupState{}
		h.dups[id] = d
	}
	d.recent = slices.DeleteFunc(d.recent, func(t time.Time) bool { return now.Sub(t) >= dupWindow })
	d.recent = append(d.recent, now)
	if len(d.recent) > dupTakeovers {
		d.recent = d.recent[len(d.recent)-dupTakeovers:]
	}
	peers := slices.DeleteFunc([]string{newPeer, oldPeer}, func(s string) bool { return s == "" })
	switch {
	case d.dup != nil && now.Sub(d.dup.Last) < dupQuiet:
		d.dup.Last = now
		d.dup.Takeovers++
		d.dup.Peers = peers
	case len(d.recent) >= dupTakeovers:
		d.dup = &Duplicate{Since: now, Last: now, Takeovers: len(d.recent), Peers: peers}
	default:
		d.dup = nil
		return false, Duplicate{}
	}
	// Dashboards hear when the warning lapses (it is worked out from the
	// time when shown: viewLocked).
	if d.timer == nil {
		d.timer = time.AfterFunc(dupQuiet+time.Second, h.changed)
	} else {
		d.timer.Reset(dupQuiet + time.Second)
	}
	if now.Sub(d.logged) >= dupLogEvery {
		d.logged = now
		warn = true
	}
	return warn, *d.dup
}

// duplicateLocked is runner id's Duplicate as the dashboard shows it (nil:
// none, or quiet for dupQuiet). h.mu must be held.
func (h *Hub) duplicateLocked(id string, now time.Time) *Duplicate {
	d := h.dups[id]
	if d == nil || d.dup == nil || now.Sub(d.dup.Last) >= dupQuiet {
		return nil
	}
	cp := *d.dup
	cp.Peers = slices.Clone(d.dup.Peers)
	return &cp
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// peerOf describes the runner connecting with r: its host name, if it sent
// one, and the address it connects from (the proxy's X-Forwarded-For entry
// with TrustProxy).
func (h *Hub) peerOf(r *http.Request) string {
	addr, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		addr = r.RemoteAddr
	}
	if h.TrustProxy {
		// The proxy appends the address it saw; earlier entries are the client's.
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				addr = ip
			}
		}
	}
	if ip := net.ParseIP(addr); ip == nil {
		addr = ""
	}
	host := r.Header.Get(HostHeader)
	switch {
	case !hostRe.MatchString(host):
		return addr
	case addr == "":
		return host
	}
	return host + " (" + addr + ")"
}

// logDuplicate logs that runner name's token is used by two runners.
func logDuplicate(name string, d Duplicate) {
	slog.Warn("two runners are using one runner's token: each connection knocks the other off. Stop the extra runner",
		"runner", name, "takeovers", d.Takeovers, "since", d.Since.Format(time.RFC3339), "connections", strings.Join(d.Peers, " and "))
}
