// Package auth signs people in to Dash: user accounts with Argon2id
// passwords (store.Accounts), server-side cookie sessions that carry the user
// and the org they're working in, and the org/membership/invitation API.
package auth

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klahr/dash/internal/applink"
	"github.com/klahr/dash/internal/branding"
	"github.com/klahr/dash/internal/httpjson"
	"github.com/klahr/dash/internal/mail"
	"github.com/klahr/dash/internal/metrics"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/orgdomain"
	"github.com/klahr/dash/internal/passhash"
	"github.com/klahr/dash/internal/store"
)

const (
	// CookieName is the session cookie over HTTPS. The __Host- prefix makes
	// browsers refuse one set with a Domain, or from another host: code on a
	// preview (<label>.preview.<Dash's host>) can't plant its own session
	// for Dash's host (cookie tossing), signing someone into its account.
	CookieName = "__Host-dash_session"
	// PlainCookieName is the session cookie over plain HTTP, where browsers
	// don't take __Host- cookies. A request that came in on a TCP port uses
	// PlainCookieName + "_" + port instead (see PlainCookieNameFor).
	PlainCookieName = "dash_session"
	sessionTTL      = 7 * 24 * time.Hour

	// The default Lockout.
	maxFailures    = 5                // per client IP …
	failureWindow  = 15 * time.Minute // … within this window, then locked out until it passes
	globalFailures = 100              // from all addresses together within the window
)

// Lockout limits failed sign-in attempts: wrong passwords, two-factor codes,
// password-reset and invitation tokens.
type Lockout struct {
	// PerIP failures from one client address within Window lock that
	// address out until the window passes (at least 1).
	PerIP int
	// Global failures from all addresses together within Window lock out
	// every new sign-in until the window passes, so many addresses can't
	// share out the guessing. Signed-in sessions carry on, and confirming
	// one's password isn't affected. 0: no global limit.
	Global int
	Window time.Duration
}

// DefaultLockout is the lockout New starts with.
var DefaultLockout = Lockout{PerIP: maxFailures, Global: globalFailures, Window: failureWindow}

type failures struct {
	count  int
	first  time.Time
	logged bool // its lockout has been logged
}

// hold is a failure counted up front by reserve, until release takes it
// back.
type hold struct {
	key    string
	f      *failures
	global *failures // nil: not counted globally
}

type Auth struct {
	acc *store.Accounts

	mu      sync.Mutex
	failed  map[string]*failures    // by client IP, and by "2fa:<user id>" for second-factor guesses
	global  *failures               // from every address (Lockout.Global)
	limits  map[string]*failures    // requests that send email, by kind and client IP or address (see rateLimit)
	tickets map[string]*loginTicket // by key: passwords checked, waiting for a second factor

	now       func() time.Time // for tests
	failDelay time.Duration    // failedAttemptDelay; NoFailDelayInTests sets 0
	recheck   time.Duration    // how often an open WebSocket re-checks its session
	legacy    string           // the single account's hash in sessions.json / oauth.json, before users

	// lookupTXT looks up DNS TXT records (tests); nil: the system resolver.
	lookupTXT func(ctx context.Context, name string) ([]string, error)

	// TrustProxy honours X-Forwarded-For and X-Forwarded-Proto from a
	// reverse proxy (Caddy, nginx, a Cloudflare Tunnel, Tailscale Serve) that
	// terminates TLS.
	// Only enable it when Dash is reachable solely through that proxy.
	TrustProxy bool

	// Public says Dash is internet-facing (-public-url or -trust-proxy): its
	// cookies are always Secure and its answers carry HSTS (see Headers).
	Public bool

	// OnRevoke is told about each token a user revokes, so what holds it
	// open (a runner's tunnel) can be closed (optional).
	OnRevoke func(store.Token)

	// OnMembersChanged is told after someone joins or leaves an org, so its
	// subscription's seats follow (billing; optional).
	OnMembersChanged func(orgID int64)
	// OnSignup is told of each new account (optional; it must not block):
	// its address confirmed, made from an invitation or by Google sign-in.
	// org is the org it joined ("" if none), via how: "email",
	// "invitation" or "google".
	OnSignup func(u store.User, org, via string)
	// InviteNotice is added to an invitation's answer as "billing" when
	// not nil: the org will need a subscription (billing; optional).
	InviteNotice func(orgID int64) any

	// Lockout limits failed sign-ins; set it before serving.
	Lockout Lockout

	// OnLockdown is told what an incident response did (lockdown.go), so
	// what keeps secrets in memory (the VAPID key, board syncs, GitHub
	// webhooks, runner registration codes) can follow (optional).
	OnLockdown func(store.LockdownResult)
	// NoticeEvery is how long the notice's emails wait between one and the
	// next (0: noticeEvery).
	NoticeEvery time.Duration
	notices     noticeMailing // the notice's emails going out

	// AuditRetention is how long the sign-in log keeps an entry (0:
	// forever). Older ones are deleted as new ones are written.
	AuditRetention time.Duration
	auditPruned    time.Time // the last time they were (under mu)

	oauth *OAuth // set by NewOAuth

	// Brand names Dash in emails, the authenticator app and the connector
	// consent page (empty fields: the defaults).
	Brand branding.Config

	// Landing, when set, answers visitors to / who aren't signed in,
	// instead of sending them to the sign-in page.
	Landing http.Handler

	mail       mail.Sender // SetMail: password reset by email, and what signup needs
	baseURL    string      // the public origin links in emails point to
	signupOpen bool        // EnableSignup

	// Domains, when set, serves each org at <slug>.<Domains.Base> (see
	// orghosts.go). Nil: one host for everything, as without it.
	Domains      *orgdomain.Domain
	handoffKey   []byte               // signs handoff tokens; new on every start
	handoffsUsed map[string]time.Time // spent handoff tokens' nonces, until they'd expire anyway

	// Google is the instance's Google sign-in client (google.go); orgs may
	// have their own, and a platform admin may set the instance's in
	// settings instead.
	Google GoogleConfig
	// PublicURL is the public origin (-public-url): Google's redirect URI
	// is on it. Empty: the base domain's, or the request's host.
	PublicURL string

	sealer       *Sealer                 // SetSecretKey: seals client secrets in the database
	rp           oidcRP                  // OpenID providers' discovery and keys
	googleIssuer string                  // tests: a fake Google
	flows        map[string]*oidcFlow    // sign-ins at a provider, by the hash of their state
	links        map[string]*pendingLink // Google identities waiting for their account's password
}

// New signs people in with the accounts in acc (see Accounts.Bootstrap for
// the first one).
func New(acc *store.Accounts) *Auth {
	passhash.Prime() // so the first unknown-name login isn't slower than the rest
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	a := &Auth{acc: acc, failed: map[string]*failures{}, limits: map[string]*failures{}, tickets: map[string]*loginTicket{}, now: time.Now, failDelay: failedAttemptDelay, Lockout: DefaultLockout, recheck: 15 * time.Second,
		handoffKey: key, handoffsUsed: map[string]time.Time{}, flows: map[string]*oidcFlow{}, links: map[string]*pendingLink{}}
	a.rp.now = func() time.Time { return a.now() }
	return a
}

// failedAttemptDelay is how long a wrong password or two-factor code waits
// before its answer, to blunt online guessing a little more.
const failedAttemptDelay = 300 * time.Millisecond

// failedAttemptWait waits after a wrong password or code (failedAttemptDelay).
func (a *Auth) failedAttemptWait() {
	if a.failDelay > 0 {
		time.Sleep(a.failDelay)
	}
}

// NoFailDelayInTests makes a's wrong passwords and codes answer at once,
// for tests that fail on purpose many times. It panics outside a test
// binary (built by go test): a server always waits.
func (a *Auth) NoFailDelayInTests() {
	if !testing.Testing() {
		panic("auth: NoFailDelayInTests outside a test")
	}
	a.failDelay = 0
}

// brand is a.Brand with its defaults.
func (a *Auth) brand() branding.Config { return a.Brand.WithDefaults() }

// Accounts are the users and orgs a signs in.
func (a *Auth) Accounts() *store.Accounts { return a.acc }

// ---- the request's identity ----

// Identity is who made a request: the session's user and active org, or a
// token's user and the org it is pinned to.
type Identity struct {
	store.Session
	// Token is set when the request came with a token instead of a session.
	Token *store.Token
	key   string // the session's key, for switching its org, or the token's hash
}

// Can reports whether the request may do what needs scope: sessions may do
// everything their user may, tokens only what they were given.
func (id *Identity) Can(scope string) bool { return id.Token == nil || id.Token.HasScope(scope) }

// Owner is who the request acts as.
func (id *Identity) Owner() model.Owner {
	o := model.Owner{User: id.User.ID}
	if id.Org != nil {
		o.Org = id.Org.ID
	}
	return o
}

type identityKey struct{}

func withIdentity(ctx context.Context, id *Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// WithSession marks ctx as a request of sess (in-process callers and tests;
// the Middleware does this for browser sessions).
func WithSession(ctx context.Context, sess store.Session) context.Context {
	return withIdentity(ctx, &Identity{Session: sess})
}

// From returns the user of a request that came through the Middleware with a
// session or an API token, or through OAuth.Bearer. Requests over a runner's
// tunnel and to public paths have none.
func From(ctx context.Context) (*Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(*Identity)
	return id, ok && id != nil
}

// ViaToken reports whether ctx's request was authenticated by a token
// rather than a browser session.
func ViaToken(ctx context.Context) bool {
	id, ok := From(ctx)
	return ok && id.Token != nil
}

// ErrSessionRequired is what a token gets for what only a signed-in browser
// may do: managing members, invitations and credentials.
var ErrSessionRequired = errors.New("not available with a token; sign in to Dash to do this")

// RequireSession rejects requests authenticated by a token. It wraps the
// routes that manage members, invitations and credentials, so a leaked token
// can't mint more tokens, let anyone in or lock anyone out.
func RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ViaToken(r.Context()) {
			writeError(w, http.StatusForbidden, ErrSessionRequired.Error())
			return
		}
		next.ServeHTTP(w, r)
	})
}

// bearer is the request's bearer token, if it sent one.
func bearer(r *http.Request) (string, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	tok = strings.TrimSpace(tok)
	return tok, ok && tok != ""
}

// tokenIdentity authenticates tok as one of kinds.
func (a *Auth) tokenIdentity(tok string, kinds ...store.TokenKind) (*Identity, error) {
	t, s, err := a.acc.Authenticate(tok, a.now(), kinds...)
	if err != nil {
		if !errors.Is(err, store.ErrTokenInvalid) {
			slog.Error("look up token", "err", err)
		}
		return nil, err
	}
	// Like a session, a person's token does nothing until they set up the
	// two-factor sign-in an org of theirs requires. Runners carry on.
	if s.NeedsPassword && t.Kind != store.TokenRunner {
		return nil, errTokenNeedsPassword
	}
	if s.Needs2FA && t.Kind != store.TokenRunner {
		return nil, errTokenNeeds2FA
	}
	return &Identity{Session: s, Token: &t, key: store.TokenHash(tok)}, nil
}

var errTokenNeeds2FA = errors.New("set up two-factor sign-in in Dash to use your tokens")

// errTokenNeedsPassword: an incident response asked the token's user for a
// new password, which they haven't chosen yet.
var errTokenNeedsPassword = errors.New("choose a new password in Dash to use your tokens")

// errNeedsPassword is what a session asked for a new password gets.
var errNeedsPassword = errors.New("choose a new password to continue")

// scopeFor is the scope r needs: read for GET and HEAD requests (and the
// read-only event stream), write for everything else, including the
// WebSockets that send (chat, terminals).
func scopeFor(r *http.Request) string {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return store.ScopeWrite
	}
	if strings.HasPrefix(r.URL.Path, "/ws/") && r.URL.Path != "/ws/events" {
		return store.ScopeWrite
	}
	return store.ScopeRead
}

// session returns the identity of r's session cookie, if valid.
func (a *Auth) session(r *http.Request) (*Identity, bool) {
	c, ok := a.sessionCookie(r)
	if !ok {
		return nil, false
	}
	key := store.TokenHash(c.Value)
	s, err := a.acc.Session(key, a.now())
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Error("look up session", "err", err)
		}
		return nil, false
	}
	return &Identity{Session: s, key: key}, true
}

// cookieName is the session cookie's name on r's answer: CookieName when
// cookies are Secure, else PlainCookieNameFor the port r came in on.
func (a *Auth) cookieName(r *http.Request) string {
	if a.secureCookie(r) {
		return CookieName
	}
	return PlainCookieNameFor(localPort(r))
}

// PlainCookieNameFor is the session cookie over plain HTTP for a Dash
// listening on port: "dash_session_<port>". Browsers don't keep cookies apart
// by port, so without it every Dash on 127.0.0.1 (a task's test copy, the
// browser tests' servers) would sign the others out by replacing their
// cookie. An empty port (a request that didn't come over TCP): PlainCookieName.
func PlainCookieNameFor(port string) string {
	if port == "" {
		return PlainCookieName
	}
	return PlainCookieName + "_" + port
}

// IsSessionCookie reports whether name is one of Dash's session cookies,
// over HTTPS or plain HTTP on any port.
func IsSessionCookie(name string) bool {
	if name == CookieName || name == PlainCookieName {
		return true
	}
	port, ok := strings.CutPrefix(name, PlainCookieName+"_")
	if !ok || port == "" {
		return false
	}
	for _, c := range port {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// localPort is the port of the server's address r was accepted on (its
// actual listen address, also when it listens on :0), or "" when that isn't
// known.
func localPort(r *http.Request) string {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok || addr == nil {
		return ""
	}
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return ""
	}
	return port
}

// sessionCookie returns r's session cookie. More than one is refused: a
// second one was planted by another host under Dash's domain (a preview),
// and the browser may well send it first.
func (a *Auth) sessionCookie(r *http.Request) (*http.Cookie, bool) {
	cs := r.CookiesNamed(a.cookieName(r))
	if len(cs) != 1 || cs[0].Value == "" {
		return nil, false
	}
	return cs[0], true
}

// clearSessionCookie signs this browser out of the session cookie.
func (a *Auth) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: a.cookieName(r), Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: a.secureCookie(r), SameSite: http.SameSiteStrictMode})
}

// startSession signs uid in on this browser with their password.
func (a *Auth) startSession(w http.ResponseWriter, r *http.Request, uid int64) error {
	return a.startSessionVia(w, r, uid, 0, newFamily(), store.MethodPassword)
}

// startSessionIn signs uid in on this browser and host, working in org (0:
// their first), as one of family's sessions (see store.Session.Family),
// signed in the way the family was.
func (a *Auth) startSessionIn(w http.ResponseWriter, r *http.Request, uid, org int64, family string) error {
	return a.startSessionVia(w, r, uid, org, family, "")
}

// startSessionVia is startSessionIn for a sign-in made with method
// (store.MethodPassword, store.MethodGoogle; "": as family's).
func (a *Auth) startSessionVia(w http.ResponseWriter, r *http.Request, uid, org int64, family, method string) error {
	tok := rand.Text()
	now := a.now()
	_ = a.acc.PruneSessions(now)
	_ = a.acc.PruneUnverified(now)
	a.ensurePersonal(uid) // before the session picks the org to start in
	if err := a.acc.CreateSessionVia(store.TokenHash(tok), uid, org, family, method, now, now.Add(sessionTTL)); err != nil {
		return err
	}
	// No Domain: the cookie is the host's alone. On the parent domain it
	// would also go to every org's subdomain and to *.preview hosts, where
	// anyone's code runs.
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName(r),
		Value:    tok,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   a.secureCookie(r),
		// Strict: the cookie is never sent on cross-site requests, which also
		// stops other sites from driving the API or opening WebSockets (CSRF).
		SameSite: http.SameSiteStrictMode,
	})
	return nil
}

// ---- lockout ----

// lockout is a.Lockout with its zero values filled in.
func (a *Auth) lockout() Lockout {
	l := a.Lockout
	if l.PerIP < 1 {
		l.PerIP = maxFailures
	}
	if l.Window <= 0 {
		l.Window = failureWindow
	}
	if l.Global < 0 {
		l.Global = 0
	}
	return l
}

// window is the failures counted for key within the current window,
// starting a new one if needed. a.mu must be held.
func (a *Auth) window(key string, l Lockout) *failures {
	f, ok := a.failed[key]
	if !ok || a.now().Sub(f.first) > l.Window {
		f = &failures{first: a.now()}
		a.failed[key] = f
	}
	return f
}

// globalWindow is the failures from every address within the current
// window. a.mu must be held.
func (a *Auth) globalWindow(l Lockout) *failures {
	if a.global == nil || a.now().Sub(a.global.first) > l.Window {
		a.global = &failures{first: a.now()}
	}
	return a.global
}

// full reports whether f has reached limit, logging the lockout the first
// time it is enforced, for fail2ban and the like. a.mu must be held.
func (a *Auth) full(f *failures, limit int, l Lockout, key string) bool {
	if f.count < limit {
		return false
	}
	if !f.logged {
		f.logged = true
		until := f.first.Add(l.Window).UTC().Format(time.RFC3339)
		if key == "" {
			metrics.SignInLockouts.Inc("global")
			slog.Warn("sign-in lockout: too many failed attempts from all addresses; new sign-ins are refused",
				"failures", f.count, "until", until)
		} else if uid, ok := strings.CutPrefix(key, "2fa:"); ok {
			metrics.SignInLockouts.Inc("2fa")
			slog.Warn("sign-in lockout: too many wrong two-factor codes", "user", uid, "failures", f.count, "until", until)
		} else {
			metrics.SignInLockouts.Inc("ip")
			slog.Warn("sign-in lockout: too many failed attempts", "ip", key, "failures", f.count, "until", until)
		}
	}
	return true
}

// lockedOut reports whether ip has too many recent failed logins, or every
// address together has.
func (a *Auth) lockedOut(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	l := a.lockout()
	if l.Global > 0 && a.full(a.globalWindow(l), l.Global, l, "") {
		return true
	}
	f, ok := a.failed[ip]
	if !ok {
		return false
	}
	if a.now().Sub(f.first) > l.Window {
		delete(a.failed, ip)
		return false
	}
	return a.full(f, l.PerIP, l, ip)
}

// reserve counts an attempt from ip as a failure up front, in the same
// critical section as the lockout check, so parallel guesses can't all
// slip past it. It counts towards the global limit too. It returns false if
// ip, or everyone, is locked out. A correct password takes the reservation
// back with release.
func (a *Auth) reserve(ip string) (*hold, bool) { return a.reserveKey(ip, true) }

// reserveLocal is reserve without the global limit: for checks by someone
// already signed in (confirming their password, enrolling a second factor),
// so a lockout of new sign-ins doesn't stop them, and for keys other than
// the client's address.
func (a *Auth) reserveLocal(key string) (*hold, bool) { return a.reserveKey(key, false) }

func (a *Auth) reserveKey(key string, global bool) (*hold, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	l := a.lockout()
	h := &hold{key: key, f: a.window(key, l)}
	if a.full(h.f, l.PerIP, l, key) {
		return nil, false
	}
	if global && l.Global > 0 {
		h.global = a.globalWindow(l)
		if a.full(h.global, l.Global, l, "") {
			return nil, false
		}
		h.global.count++
	}
	h.f.count++
	return h, true
}

// release undoes a reservation from reserve, unless its window has since
// been replaced.
func (a *Auth) release(h *hold) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if h.global != nil && a.global == h.global && h.global.count > 0 {
		h.global.count--
	}
	if a.failed[h.key] != h.f {
		return
	}
	if h.f.count--; h.f.count <= 0 {
		delete(a.failed, h.key)
	}
}

var (
	errLockedOut = errors.New("too many failed attempts, try again later")
	errBadLogin  = errors.New("invalid username or password")
)

// verify checks password against uid's account, upgrading a hash made with
// weaker parameters. It takes as long whether or not the account exists.
func (a *Auth) verify(u store.User, hash string, found bool, password string) bool {
	if !found {
		passhash.SpendVerifyTime(password)
		return false
	}
	ok, rehash, err := passhash.Verify(hash, password)
	if err != nil {
		slog.Error("verify password", "user", u.ID, "err", err)
	}
	if ok && rehash {
		if h, err := passhash.Hash(password); err == nil {
			_ = a.acc.Rehash(u.ID, h)
		}
	}
	return ok
}

// attempt checks a login (a username or email) from ip, counting failures
// towards its lockout. A right password doesn't yet wipe ip's earlier
// failures: for an account with two-factor sign-in that waits for the code
// (signedInFrom).
func (a *Auth) attempt(ip, login, password string) (store.User, error) {
	f, ok := a.reserve(ip)
	if !ok {
		return store.User{}, errLockedOut
	}
	u, hash, err := a.acc.Credentials(login)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.User{}, err
	}
	if !a.verify(u, hash, err == nil, password) {
		a.failedAttemptWait() // blunt online guessing a little more
		return store.User{}, errBadLogin
	}
	a.release(f)
	// Only someone with the password learns the account waits for its link.
	if unverified, err := a.acc.Unverified(u.ID); err != nil || unverified {
		if err != nil {
			return store.User{}, err
		}
		return store.User{}, errUnverified
	}
	if disabled, err := a.acc.Disabled(u.ID); err != nil || disabled {
		if err != nil {
			return store.User{}, err
		}
		return store.User{}, store.ErrAccountDisabled
	}
	// An incident response asked for a new password: the old one may have
	// leaked, so it doesn't sign in (and can't choose the new one).
	if need, err := a.acc.NeedsPassword(u.ID); err != nil || need {
		if err != nil {
			return store.User{}, err
		}
		return store.User{}, errPasswordReset
	}
	return u, nil
}

// signedInFrom forgets ip's failed attempts once someone has signed in from
// it with every factor their account has.
func (a *Auth) signedInFrom(ip string) {
	a.mu.Lock()
	delete(a.failed, ip)
	a.mu.Unlock()
}

// ErrBadPassword, ErrPasswordRequired and ErrLockedOut are what
// ConfirmPassword reports.
var (
	ErrBadPassword = errors.New("wrong password")
	// ErrPasswordRequired is ErrBadPassword (errors.Is) for no password at
	// all.
	ErrPasswordRequired error = passwordRequired{}
	ErrLockedOut              = errLockedOut
)

type passwordRequired struct{}

func (passwordRequired) Error() string { return "password required" }
func (passwordRequired) Unwrap() error { return ErrBadPassword }

// ConfirmPassword re-checks the signed-in user's password before something
// destructive or sensitive. Wrong guesses count towards the same lockout as
// logins. A request from the hub over a runner's tunnel passes: the hub
// asked its user.
func (a *Auth) ConfirmPassword(r *http.Request, password string) error {
	if FromHub(r.Context()) {
		return nil
	}
	id, ok := From(r.Context())
	if !ok {
		return ErrBadPassword
	}
	if id.Token != nil {
		return ErrSessionRequired
	}
	// Per address only: a global lockout of new sign-ins mustn't stop
	// someone already signed in.
	if has, err := a.acc.HasPassword(id.User.ID); err == nil && !has {
		// An account made by signing in with Google has no password: a
		// recent Google sign-in confirms instead.
		if id.Method == store.MethodGoogle && !id.AuthAt.IsZero() && a.now().Sub(id.AuthAt) <= reauthWindow {
			return nil
		}
		return ErrReauthGoogle
	}
	if password == "" {
		return ErrPasswordRequired // not a guess: it doesn't count towards the lockout
	}
	f, ok := a.reserveLocal(a.clientIP(r))
	if !ok {
		return errLockedOut
	}
	hash, err := a.acc.PasswordHash(id.User.ID)
	if !a.verify(id.User, hash, err == nil, password) {
		a.failedAttemptWait()
		return ErrBadPassword
	}
	a.release(f)
	return nil
}

// ErrReauthGoogle is what ConfirmPassword says to an account without a
// password whose Google sign-in isn't recent.
var ErrReauthGoogle = errors.New("your account signs in with Google and has no password: sign out, sign in with Google again and retry within 10 minutes (or choose a password with “Forgot password?”)")

type hubKey struct{}

// WithHub marks ctx as a request the hub sent through this runner's tunnel.
// The tunnel authenticated it; the hub asked its own user for passwords.
func WithHub(ctx context.Context) context.Context { return context.WithValue(ctx, hubKey{}, true) }

// FromHub reports whether ctx is a request from the hub over a runner tunnel.
func FromHub(ctx context.Context) bool { v, _ := ctx.Value(hubKey{}).(bool); return v }

// FromMachine reports whether ctx is a request from another Dash rather than
// a person: the hub over a runner's tunnel. It acts for the whole of this
// Dash; the hub checked its own user.
func FromMachine(ctx context.Context) bool { return FromHub(ctx) }

// Secure reports whether the browser reached Dash over HTTPS.
func (a *Auth) Secure(r *http.Request) bool {
	return r.TLS != nil || (a.TrustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
}

func (a *Auth) clientIP(r *http.Request) string {
	if a.TrustProxy {
		// The proxy appends the address it saw; earlier entries are client-supplied.
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	return clientIP(r)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

var (
	writeJSON  = httpjson.Write
	writeError = httpjson.Error
)

// signInRefusal maps an error of attempt, secondFactor or starting the
// session to what the sign-in answers: the status, the message, and a code
// the page acts on ("" for none). An error it doesn't know is a 500.
func (a *Auth) signInRefusal(err error) (status int, msg, code string) {
	switch {
	case errors.Is(err, errLockedOut):
		return http.StatusTooManyRequests, err.Error(), ""
	case errors.Is(err, errBadLogin), errors.Is(err, errBadCode):
		return http.StatusUnauthorized, err.Error(), ""
	case errors.Is(err, errUnverified):
		return http.StatusForbidden, err.Error(), "unverified"
	case errors.Is(err, store.ErrAccountDisabled):
		return http.StatusForbidden, err.Error(), "disabled"
	case errors.Is(err, errPasswordReset):
		return http.StatusForbidden, a.passwordResetMessage(), codePasswordReset
	}
	return http.StatusInternalServerError, "sign-in failed", ""
}

// refuseSignIn answers a sign-in that failed with err, as signInRefusal
// maps it, and logs an unexpected error under what.
func (a *Auth) refuseSignIn(w http.ResponseWriter, what string, err error) {
	status, msg, code := a.signInRefusal(err)
	switch {
	case status == http.StatusInternalServerError:
		slog.Error(what, "err", err)
		writeError(w, status, msg)
	case code != "":
		writeJSON(w, status, map[string]string{"error": msg, "code": code})
	default:
		writeError(w, status, msg)
	}
}

// Login handles POST /api/login {"username","password"}; username may also
// be the account's email. Without two-factor sign-in it starts a session and
// answers {"ok":true}, with "enrol_2fa":true when an org of theirs requires
// two-factor sign-in they haven't set up. With it, it answers
// {"totp_required":true,"ticket":…} and the code goes to /api/login/totp.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	ip := a.clientIP(r)
	if a.lockedOut(ip) {
		writeError(w, http.StatusTooManyRequests, errLockedOut.Error())
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Link     string `json:"link"` // a Google identity waiting for this password (google.go)
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	u, err := a.attempt(ip, strings.TrimSpace(req.Username), req.Password)
	if err != nil {
		a.refuseSignIn(w, "login", err)
		return
	}
	if u.TOTP {
		writeJSON(w, http.StatusOK, map[string]any{"totp_required": true,
			"ticket": a.newTicketFor(&loginTicket{user: u.ID, method: store.MethodPassword, link: req.Link})})
		return
	}
	a.signedInFrom(ip)
	if err := a.startSession(w, r, u.ID); err != nil {
		slog.Error("create session", "err", err)
		writeError(w, http.StatusInternalServerError, "sign-in failed")
		return
	}
	enrol, err := a.acc.Requires2FA(u.ID)
	if err != nil {
		slog.Error("login", "err", err)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "enrol_2fa": enrol, "google_linked": a.redeemLink(r, req.Link, u.ID)})
}

// Logout handles POST /api/logout. It signs out the session's whole
// family: with org subdomains, the base domain's and every org's this
// browser was handed to. A form post (the org picker's) goes on to the
// sign-in page.
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	if c, ok := a.sessionCookie(r); ok {
		_ = a.acc.DeleteSessionFamily(store.TokenHash(c.Value))
	}
	a.clearSessionCookie(w, r)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		http.Redirect(w, r, "/login.html", http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Public paths reachable without a session: the login and invitation pages
// and their assets.
// notifyActionPrefix is notify.ActionPath: the Approve/Deny buttons of
// ntfy notifications, whose signed token in the path is the credential.
const notifyActionPrefix = "/api/notify/permission/"

// notifyUnsubscribePrefix is notify.UnsubscribePath: the unsubscribe links
// of summary emails, whose signed token in the path is the credential.
const notifyUnsubscribePrefix = "/api/notify/unsubscribe/"

// publicPath reports whether path is served without signing in.
func publicPath(path string) bool {
	return public[path] || strings.HasPrefix(path, notifyActionPrefix) || strings.HasPrefix(path, notifyUnsubscribePrefix) || TrackerWebhookPath(path) ||
		strings.HasPrefix(path, claudeStatusPrefix) || runnerExt(path)
}

// claudeStatusPrefix is claudestatus.WebhookPrefix: Claude's status page
// posts there, with the webhook's token in the path as its credential.
const claudeStatusPrefix = "/api/claude-status/webhook/"

// TrackerWebhookPath reports whether path is a project's board backend
// webhook, /api/projects/{id}/tracker/webhook: an external tracker calls it,
// verified with the project's own webhook secret (internal/tracker).
func TrackerWebhookPath(path string) bool {
	id, ok := strings.CutPrefix(path, "/api/projects/")
	if !ok {
		return false
	}
	id, ok = strings.CutSuffix(id, "/tracker/webhook")
	return ok && id != "" && !strings.ContainsAny(id, "/.%")
}

var public = map[string]bool{
	"/login.html":           true,
	"/login.js":             true,
	"/twofactor.js":         true,
	"/pagekit.js":           true,
	"/invite.html":          true,
	"/invite.js":            true,
	"/style.css":            true,
	"/favicon.svg":          true,
	"/manifest.webmanifest": true,
	"/sw.js":                true, // service worker updates must not hit the login redirect
	"/projecticon.js":       true, // sw.js imports it
	"/wall.js":              true, // the wall view's script: a TV with a wall token has no session
	"/time.js":              true, // wall.js imports it
	"/walllogic.js":         true, // wall.js and its views import it
	"/eta.js":               true, // walllogic.js imports it
	"/runnerstate.js":       true, // the wall's Dashboard view imports it
	"/api/login":            true,
	"/api/login/totp":       true, // the login's ticket is its credential
	// An invitation link's token is its own credential.
	"/api/invitations/lookup":   true,
	"/api/invitations/register": true,
	"/api/invitations/decline":  true,
	// Signing up and resetting a password: before there's a session.
	"/api/signup":          true,
	"/api/signup/resend":   true,
	"/api/signup/verify":   true,
	"/api/password/forgot": true,
	"/api/password/reset":  true,
	// Signing in with Google (google.go): before there's a session.
	GoogleStartPath:    true,
	GoogleCallbackPath: true,
	googleStatusPath:   true,
	// Claude Code's permission prompts and the chat's Dash tools; authenticated
	// by a per-run bearer token instead.
	"/mcp/permissions": true,
	"/mcp/dash":        true,
	// Runners: a registration code, or the runner's own token.
	"/runner/register": true,
	"/runner/connect":  true,
	"/runner/report":   true,
	"/runner/mcp/dash": true,
	// The runner installer and the hub's version: nothing secret.
	"/runner/install.sh":  true,
	"/runner/install.ps1": true,
	"/runner/version":     true,
	// Stripe's events: signed with the webhook secret (billing).
	"/api/billing/webhook": true,
	// GitHub's webhook deliveries: signed with the repository's webhook
	// secret (ci.Hooks, ci.HookPath).
	"/api/github/hook": true,
	// Coming back from Stripe Checkout or the portal: a page that only goes
	// on to /?billing=… (billingreturn.go).
	BillingReturnPath: true,
}

// WallPaths are the wall view's page, data, project icons and avatars. Opened with
// ?token=, they skip the session: the handler checks the token (a
// store.WallToken), which grants these paths and nothing else. Without one,
// they need a session as usual.
var WallPaths = map[string]bool{"/wall": true, "/api/wall": true, "/api/wall/icon": true, "/api/wall/avatar": true}

// wallToken reports whether r is a GET of a wall path carrying a token.
func wallToken(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && WallPaths[r.URL.Path] && r.URL.Query().Get("token") != ""
}

// publicAsset reports whether path is a static file pages need before
// there's a session: the sign-in and invitation pages' images and the
// self-hosted fonts, and the wall's views (web/static/wallviews/) and the
// Three.js its Dive view draws with (vendor/three/), which a TV with only a
// wall token loads. None of them hold data.
func publicAsset(path string) bool {
	return strings.HasPrefix(path, "/img/") || strings.HasPrefix(path, "/vendor/fonts/") || strings.HasPrefix(path, "/wallviews/") ||
		strings.HasPrefix(path, "/vendor/three/")
}

// orgFree are the API paths a signed-in user with no org may use: who am I,
// sign out, pick an org, and join one.
func orgFree(path string) bool {
	switch path {
	case "/api/me", "/api/logout", "/api/orgs", "/api/auth/switch-org", "/api/invitations/accept":
		return true
	}
	return false
}

// Middleware requires a valid session for everything except public paths,
// and a membership of the session's org for the API. It checks both on
// every request, so removing a member or signing a session out takes effect
// at once; open WebSockets check again every few seconds and are closed.
// Unauthenticated API and WebSocket calls get 401; page loads are redirected
// to the login page.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.sameOrigin(w, r) { // CSRF: see sameOrigin
			return
		}
		if a.Domains != nil {
			var done bool
			if r, done = a.serveDomains(w, r, next); done {
				return
			}
		}
		// Static artwork (login page images, icons) is public too.
		if publicPath(r.URL.Path) || publicAsset(r.URL.Path) || a.oauth.public(r.URL.Path) || branding.PublicPath(r.URL.Path) || wallToken(r) {
			next.ServeHTTP(w, r)
			return
		}
		api := isAPI(r.URL.Path)
		if tok, ok := bearer(r); ok {
			a.serveToken(w, r, tok, api, next)
			return
		}
		id, ok := a.session(r)
		if !ok {
			if api {
				writeError(w, http.StatusUnauthorized, "login required")
				return
			}
			if r.URL.Path == "/" && a.Landing != nil {
				a.Landing.ServeHTTP(w, r)
				return
			}
			login := "/login.html"
			if strings.HasPrefix(r.URL.Path, "/preview/") || r.URL.Path == "/wall" || a.Domains != nil && strings.HasPrefix(r.URL.Path, "/go/") ||
				applink.Is(r.URL.Path) || r.URL.Path == "/" && r.URL.RawQuery != "" {
				// Opening a preview (say from its QR code), an org's
				// subdomain, or a link into the app (a task, a card, a
				// view; or an older /?project=…&task=… one) continues
				// there after signing in.
				login += "?next=" + url.QueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, login, http.StatusSeeOther)
			return
		}
		a.serveSession(w, r, id, api, next)
	})
}

// serveSession passes a request with a valid session on to next as id, once
// id has set up the second factor an org requires and has an org to work in.
func (a *Auth) serveSession(w http.ResponseWriter, r *http.Request, id *Identity, api bool, next http.Handler) {
	if id.NeedsPassword && !passwordFree(r.URL.Path) {
		// An incident response asked for a new password: nothing else
		// works until they choose one (password.go).
		if api {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": errNeedsPassword.Error(), "code": codeNeedsPassword})
			return
		}
		http.Redirect(w, r, "/login.html?change=1", http.StatusSeeOther)
		return
	}
	if id.Needs2FA && !twoFactorFree(r.URL.Path) {
		// An org of theirs requires two-factor sign-in: set it up first.
		if api {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "set up two-factor sign-in to continue", "code": "2fa_required"})
			return
		}
		http.Redirect(w, r, "/login.html?enrol=1", http.StatusSeeOther)
		return
	}
	if id.Org == nil && api && !orgFree(r.URL.Path) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "you aren't a member of any organization", "code": "no_org"})
		return
	}
	if !orgFree(r.URL.Path) && a.googleRefusesIdentity(id) {
		a.answerGoogleRequired(w, r, id, api)
		return
	}
	r = r.WithContext(withIdentity(r.Context(), id))
	if base, _ := r.Context().Value(baseHostKey{}).(bool); base && (r.URL.Path == "/" || r.URL.Path == "/index.html") &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) {
		// The base domain's front page is the org picker: the board is on
		// each org's subdomain.
		a.picker(w, r, id)
		return
	}
	w = a.watch(w, r, id)
	next.ServeHTTP(w, r)
}

// serveToken passes an API request with an API token on to next, as the
// token's user in the token's org, if the token is valid and has the scope
// the request needs.
func (a *Auth) serveToken(w http.ResponseWriter, r *http.Request, tok string, api bool, next http.Handler) {
	if !api {
		writeError(w, http.StatusUnauthorized, "tokens only work on the API")
		return
	}
	id, err := a.tokenIdentity(tok, store.TokenAPI)
	if errors.Is(err, errTokenNeeds2FA) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error(), "code": "2fa_required"})
		return
	}
	if errors.Is(err, errTokenNeedsPassword) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error(), "code": codeNeedsPassword})
		return
	}
	if err != nil || !a.pinned(r, id) { // on an org's subdomain, only that org's tokens
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeError(w, http.StatusUnauthorized, store.ErrTokenInvalid.Error())
		return
	}
	if need := scopeFor(r); !id.Can(need) {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q`, need))
		writeError(w, http.StatusForbidden, "this token doesn't have the "+need+" scope")
		return
	}
	r = r.WithContext(withIdentity(r.Context(), id))
	w = a.watch(w, r, id)
	next.ServeHTTP(w, r)
}

// watch wraps w in a watchedConn when r opens a WebSocket: one of this
// Dash's (/ws/…) or, for platform admins, a runner's (/peer/{name}/ws/…),
// which also needs its user to stay a platform admin.
func (a *Auth) watch(w http.ResponseWriter, r *http.Request, id *Identity) http.ResponseWriter {
	if strings.HasPrefix(r.URL.Path, "/ws/") {
		return &watchedConn{ResponseWriter: w, a: a, r: r, id: id}
	}
	if isPeerSocket(r.URL.Path) {
		return &watchedConn{ResponseWriter: w, a: a, r: r, id: id, admin: true}
	}
	return w
}

// isPeerSocket reports whether path is /peer/{name}/ws/….
func isPeerSocket(path string) bool {
	rest, ok := strings.CutPrefix(path, "/peer/")
	if !ok {
		return false
	}
	_, rest, ok = strings.Cut(rest, "/")
	return ok && strings.HasPrefix(rest, "ws/")
}

// stillValid reports whether the session or token behind id still exists,
// its user still belongs to the org they connected in, (for a session) no
// org requires a second factor they lack, and, when admin is set, they are
// still a platform admin.
func (a *Auth) stillValid(id *Identity, admin bool) bool {
	if id.Token != nil {
		_, s, err := a.acc.AuthenticateHash(id.key, a.now(), id.Token.Kind)
		return err == nil && (!admin || s.User.PlatformAdmin)
	}
	s, err := a.acc.Session(id.key, a.now())
	if err != nil || s.Needs2FA || s.NeedsPassword || admin && !s.User.PlatformAdmin {
		return false
	}
	if id.Org == nil {
		return true
	}
	_, err = a.acc.Membership(s.User.ID, id.Org.ID)
	return err == nil
}

// watchedConn closes a hijacked (WebSocket) connection once its session
// stops being valid.
type watchedConn struct {
	http.ResponseWriter
	a     *Auth
	r     *http.Request
	id    *Identity
	admin bool // the socket also needs a platform admin (a runner's, over /peer)
}

func (w *watchedConn) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *watchedConn) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return conn, rw, err
	}
	go func() {
		t := time.NewTicker(w.a.recheck)
		defer t.Stop()
		for {
			select {
			case <-w.r.Context().Done(): // the handler returned
				return
			case <-t.C:
				if !w.a.stillValid(w.id, w.admin) {
					conn.Close()
					return
				}
			}
		}
	}()
	return conn, rw, nil
}

// ---- before users ----

// Legacy names the single account of Dash before users, so its sessions
// (ImportSessions) and OAuth tokens (OAuth.Keep) carry over to the account
// Bootstrap made from it.
func (a *Auth) Legacy(username, password string) {
	u, p := sha256.Sum256([]byte(username)), sha256.Sum256([]byte(password))
	h := sha256.Sum256(append(u[:], p[:]...))
	a.legacy = hex.EncodeToString(h[:])
}

// legacyUser is the account the legacy files' sessions and tokens belong
// to, if they were made for the current credentials.
func (a *Auth) legacyUser(account string) (int64, bool) {
	if a.legacy == "" || subtle.ConstantTimeCompare([]byte(account), []byte(a.legacy)) != 1 {
		return 0, false
	}
	u, err := a.acc.EnvUser()
	return u.ID, err == nil
}

// ImportSessions moves the sessions of a sessions.json from before users
// into the database, as the env account's, so upgrading signs nobody out.
// The file is renamed to <path>.imported.
func (a *Auth) ImportSessions(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f struct {
		Account  string `json:"account"`
		Sessions map[string]struct {
			Expires time.Time `json:"expires"`
		} `json:"sessions"`
	}
	if json.Unmarshal(b, &f) == nil {
		if uid, ok := a.legacyUser(f.Account); ok {
			now := a.now()
			for key, s := range f.Sessions {
				if now.Before(s.Expires) {
					if err := a.acc.CreateSession(key, uid, now, s.Expires); err != nil {
						return err
					}
				}
			}
		}
	}
	return os.Rename(path, path+".imported")
}
