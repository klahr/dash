package notify

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/klahr/dash/internal/applink"
	"github.com/klahr/dash/internal/metrics"
	"github.com/klahr/dash/internal/model"
)

// Web Push (RFC 8030) to the browsers that turned notifications on: the
// installed app hears about reviews, failures, approvals and failing builds
// while it is closed. Each push is encrypted for its browser (RFC 8291,
// aes128gcm) and signed with the hub's VAPID key (RFC 8292), so the push
// service (Google's, Mozilla's, Apple's) sees neither what it carries nor
// can it send in Dash's name.

// PushEvents are the events that can be pushed to browsers; each user
// chooses theirs (Account → Notifications), model.DefaultPush until then.
var PushEvents = model.PushChoices

// PushStore is what Web Push reads and writes: the browsers subscribed to
// a project's org.
type PushStore interface {
	ProjectOrg(projectID string) (int64, bool)
	// PushSubscriptionsForOrg lists the subscriptions of org's members made in org.
	PushSubscriptionsForOrg(org int64) ([]model.PushSubscription, error)
	DeletePushSubscription(id string) error
	RecordPushDelivery(id string, at time.Time, errMsg string) error
}

// pushPrefs is a PushStore that knows each user's notification settings
// (which events they want pushed, whose tasks) and who is in an org.
// Without it, everyone gets model.DefaultNotifySettings, and a task's
// creator is taken to be in its org.
type pushPrefs interface {
	PushSettingsFor(user, org int64) (model.NotifySettings, error)
	IsOrgMember(user, org int64) (bool, error)
}

// roleStore is a Store (or PushStore) that knows members' roles: a
// planner is pushed card news and deploys only (they see nothing else).
type roleStore interface {
	OrgRole(user, org int64) (string, error)
}

// rolePlanner is store.RolePlanner.
const rolePlanner = "planner"

// roles looks members' roles up, once each, for one notification.
type roles struct {
	n     *Notifier
	org   int64
	known map[int64]string
}

func (n *Notifier) roles(org int64) *roles { return &roles{n: n, org: org, known: map[int64]string{}} }

// of is user's role in the org ("" if they aren't in it, or if no store
// knows roles: then everyone counts as a member).
func (r *roles) of(user int64) string {
	if role, ok := r.known[user]; ok {
		return role
	}
	role := "member"
	rs, ok := r.n.Store.(roleStore)
	if !ok {
		rs, ok = r.n.Push.(roleStore)
	}
	if ok {
		var err error
		if role, err = rs.OrgRole(user, r.org); err != nil {
			slog.Error("notifications: member's role", "user", user, "org", r.org, "err", err)
			role = ""
		}
	}
	r.known[user] = role
	return role
}

func (r *roles) planner(user int64) bool { return r.of(user) == rolePlanner }

// plannerMay reports whether a planner may be pushed an event of type ev:
// card news only, as Planning is all they open.
func plannerMay(ev model.NotifyEvent) bool { return ev == model.NotifyCard }

// wantsPush reports whether user wants note pushed in org: its event, and
// for a task event, its task (owners are who answer for it, none: nobody,
// see taskOwners). want caches the settings for one notification.
func (n *Notifier) wantsPush(want map[int64]model.NotifySettings, user, org int64, note Notification, owners []int64) bool {
	set, ok := want[user]
	if !ok {
		set = model.DefaultNotifySettings()
		if pp, isPP := n.Push.(pushPrefs); isPP {
			var err error
			if set, err = pp.PushSettingsFor(user, org); err != nil {
				slog.Error("notifications: push settings", "user", user, "err", err)
				set = model.DefaultNotifySettings()
			}
		}
		want[user] = set
	}
	if note.Type == model.NotifyCard {
		return set.Cards
	}
	if !slices.Contains(set.Push, note.Type) {
		return false
	}
	return !model.TaskEvent(note.Type) || set.WantsTaskOf(user, owners)
}

// taskOwners are who answer for note's task in org: the people its
// planner creator handed it to (see Notification.byPlanner), else its
// creator; none when no person does (made by Dash, by an account since
// deleted, or by someone no longer in org), so that it reaches everyone
// who wants it.
func (n *Notifier) taskOwners(note Notification, org int64) []int64 {
	if !model.TaskEvent(note.Type) {
		return nil
	}
	if note.byPlanner {
		return note.owners
	}
	if c := n.pushCreator(note, org); c > 0 {
		return []int64{c}
	}
	return nil
}

// pushCreator is who answers for note's task in org: its creator, or 0
// when no person does (made by Dash, by an account since deleted, or by
// someone no longer in org), so that it reaches everyone who wants it.
func (n *Notifier) pushCreator(note Notification, org int64) int64 {
	if !model.TaskEvent(note.Type) || note.creator <= 0 {
		return 0
	}
	pp, ok := n.Push.(pushPrefs)
	if !ok {
		return note.creator
	}
	member, err := pp.IsOrgMember(note.creator, org)
	if err != nil {
		slog.Error("notifications: task creator's membership", "user", note.creator, "org", org, "err", err)
		return 0 // better everyone than no one
	}
	if !member {
		return 0
	}
	return note.creator
}

// ErrPushGone is what a push to a subscription the browser dropped (404,
// 410) gives: it is deleted.
var ErrPushGone = errors.New("the browser's subscription has ended")

var b64 = base64.RawURLEncoding

// decodeB64 accepts base64url with or without padding (browsers send
// either), and standard base64.
func decodeB64(s string) ([]byte, error) {
	s = strings.TrimRight(s, "=")
	s = strings.NewReplacer("+", "-", "/", "_").Replace(s)
	return b64.DecodeString(s)
}

// VAPIDKey is the hub's Web Push signing key (P-256).
type VAPIDKey struct {
	priv *ecdsa.PrivateKey
	// Public is the key browsers subscribe with: the uncompressed point,
	// base64url (the applicationServerKey).
	Public string
}

// NewVAPIDPrivateKey makes a new key, as ParseVAPIDKey reads it.
func NewVAPIDPrivateKey() (string, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	b, err := k.Bytes()
	if err != nil {
		return "", err
	}
	return b64.EncodeToString(b), nil
}

// ParseVAPIDKey reads a key made by NewVAPIDPrivateKey: the private
// scalar, base64url.
func ParseVAPIDKey(private string) (*VAPIDKey, error) {
	raw, err := decodeB64(private)
	if err != nil {
		return nil, fmt.Errorf("VAPID key: %w", err)
	}
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, fmt.Errorf("VAPID key: %w", err)
	}
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &VAPIDKey{priv: k, Public: b64.EncodeToString(pub)}, nil
}

// jwt is the VAPID token for a push service (aud: its origin), valid 12
// hours, with sub as the contact the push service may reach the sender at.
func (k *VAPIDKey) jwt(aud, sub string, now time.Time) (string, error) {
	head := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, _ := json.Marshal(map[string]any{"aud": aud, "exp": now.Add(12 * time.Hour).Unix(), "sub": sub})
	in := head + "." + b64.EncodeToString(claims)
	h := sha256.Sum256([]byte(in))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return in + "." + b64.EncodeToString(sig), nil
}

// CheckPushKeys validates a browser subscription's keys: p256dh, its P-256
// public key (uncompressed), and auth, its 16-byte secret.
func CheckPushKeys(p256dh, auth string) error {
	pub, err := decodeB64(p256dh)
	if err != nil {
		return errors.New("the subscription's p256dh key isn't base64url")
	}
	if _, err := ecdh.P256().NewPublicKey(pub); err != nil {
		return errors.New("the subscription's p256dh key isn't a P-256 public key")
	}
	sec, err := decodeB64(auth)
	if err != nil || len(sec) != 16 {
		return errors.New("the subscription's auth secret must be 16 bytes, base64url")
	}
	return nil
}

// pushRecordSize is the one record's size (RFC 8188 rs); payloads must
// fit in it with the padding delimiter and the tag.
const pushRecordSize = 4096

// encryptPush encrypts plaintext for a browser (RFC 8291) with a fresh
// ephemeral key and salt.
func encryptPush(plaintext []byte, p256dh, auth string) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	eph, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	ua, err := decodeB64(p256dh)
	if err != nil {
		return nil, err
	}
	secret, err := decodeB64(auth)
	if err != nil {
		return nil, err
	}
	return encryptPushWith(plaintext, ua, secret, salt, eph)
}

// encryptPushWith is encryptPush with the salt and the application
// server's ephemeral key given (tests use RFC 8291's example).
func encryptPushWith(plaintext, uaPublic, authSecret, salt []byte, as *ecdh.PrivateKey) ([]byte, error) {
	if len(plaintext)+17 > pushRecordSize {
		return nil, errors.New("push payload too large")
	}
	uaKey, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, err
	}
	shared, err := as.ECDH(uaKey)
	if err != nil {
		return nil, err
	}
	asPublic := as.PublicKey().Bytes()
	info := "WebPush: info\x00" + string(uaPublic) + string(asPublic)
	ikm, err := hkdf.Key(sha256.New, shared, authSecret, info, 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Write(salt)
	_ = binary.Write(&out, binary.BigEndian, uint32(pushRecordSize))
	out.WriteByte(byte(len(asPublic)))
	out.Write(asPublic)
	record := append(append([]byte{}, plaintext...), 0x02) // the last (only) record's delimiter
	out.Write(gcm.Seal(nil, nonce, record, nil))
	return out.Bytes(), nil
}

// PushAction is a button on a pushed notification: the service worker
// posts to URL (a path on Dash) when it's pressed.
type PushAction struct {
	Action string `json:"action"`
	Title  string `json:"title"`
	URL    string `json:"url"`
}

// PushPayload is what the service worker (web/static/sw.js) gets: what to
// show, and where a click goes (a path on Dash).
type PushPayload struct {
	Type    model.NotifyEvent `json:"type"`
	Title   string            `json:"title"`
	Body    string            `json:"body,omitempty"`
	Tag     string            `json:"tag"`
	URL     string            `json:"url"`
	Actions []PushAction      `json:"actions,omitempty"`
	// Icon is the project's image (a path on Dash, which needs the
	// session); without one the service worker draws Initial on Color, as
	// the sidebar does. All empty for news about no project: Dash's icon.
	Icon    string `json:"icon,omitempty"`
	Initial string `json:"initial,omitempty"`
	Color   string `json:"color,omitempty"`
}

// pushPayload is how n shows on a phone or desktop. tag matches the one the
// open app uses for the same task, so one replaces the other.
func pushPayload(n Notification, actions []PushAction) PushPayload {
	p := PushPayload{Type: n.Type, Title: n.Head() + ": " + oneLine(n.subject(), 120), URL: "/", Actions: actions}
	var body []string
	if (n.Task != nil || n.Goal != nil || n.Issue != nil || n.Card != nil) && n.Project.Name != "" {
		body = append(body, n.Project.Name)
	}
	if n.Message != "" {
		body = append(body, oneLine(n.Message, 300))
	}
	p.Body = strings.Join(body, "\n")
	pid := n.Project.ID
	if n.Type == model.NotifyDisk {
		pid = ""
	}
	if pid != "" {
		p.URL = applink.Project(pid)
		if n.Project.Icon != "" {
			p.Icon = "/api/uploads/" + n.Project.Icon
		}
		if r, _ := utf8.DecodeRuneInString(n.Project.Name); r != utf8.RuneError {
			p.Initial = strings.ToUpper(string(r))
		}
		p.Color = n.Project.Color
	}
	switch {
	case n.Type == model.NotifyCard && n.Card != nil:
		p.URL = applink.Card(n.Card.ID) // a planner's link goes to their Planning page
		p.Tag = "dash-" + n.ID          // each its own: a mention isn't replaced by the next
	case n.Task != nil && n.Task.ID != "" && n.Type != model.NotifyTest:
		p.URL = itemURL(pid, n.Task.ID, applink.Task)
		p.Tag = "dash-" + n.Task.ID
	case n.Type == model.NotifyGoal && n.Goal != nil:
		p.URL = itemURL(pid, n.Goal.ID, applink.Goal)
		p.Tag = "dash-goal-" + n.Goal.ID
	case n.Type == model.NotifyIssue && n.Issue != nil:
		p.URL = itemURL(pid, n.Issue.ID, applink.Task) // the draft task made for it
		p.Tag = "dash-issue-" + n.Issue.ID
	case n.Type == model.NotifyDeploy && n.Deploy != nil:
		p.URL = itemURL(pid, n.Deploy.ID, applink.Deploy)
		p.Tag = "dash-deploy-" + n.Deploy.ID
	case n.Type == model.NotifyBuild:
		p.Tag = "dash-build-" + n.Project.ID
	case n.Type == model.NotifyDisk && n.Runner != nil:
		p.Tag = "dash-disk-" + n.Runner.ID
	case n.Backup != nil:
		p.Tag = "dash-backup" // the latest news of backups replaces the last
	default:
		p.Tag = "dash-" + n.ID
	}
	if n.Type == model.NotifyPermission && n.Permission != nil {
		p.Tag = "dash-perm-" + n.Permission.ID
	}
	return p
}

// itemURL is the app's path to a task, goal or issue of project pid; "/"
// without a project.
func itemURL(pid, id string, path func(pid, id string) string) string {
	if pid == "" {
		return "/"
	}
	return path(pid, id)
}

// pushRequest builds the request delivering payload to sub, signed with
// key; sub is the VAPID contact.
func pushRequest(ctx context.Context, key *VAPIDKey, sub model.PushSubscription, contact string, payload []byte, ttl time.Duration, urgent bool, now time.Time) (*http.Request, error) {
	u, err := url.Parse(sub.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("the subscription's endpoint isn't an https URL")
	}
	body, err := encryptPush(payload, sub.P256dh, sub.Auth)
	if err != nil {
		return nil, err
	}
	tok, err := key.jwt(u.Scheme+"://"+u.Host, contact, now)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "vapid t="+tok+", k="+key.Public)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(ttl/time.Second)))
	if urgent {
		req.Header.Set("Urgency", "high")
	} else {
		req.Header.Set("Urgency", "normal")
	}
	req.Header.Set("User-Agent", "Dash-Push/1")
	return req, nil
}

// pushContact is the VAPID "sub" claim: Dash's own address when it has an
// https one, which tells the push service whose pushes these are.
func pushContact(origin string) string {
	if strings.HasPrefix(origin, "https://") {
		return origin
	}
	return "mailto:webpush@dash.invalid"
}

// sendPush makes one attempt to push payload to sub.
func (n *Notifier) sendPush(ctx context.Context, sub model.PushSubscription, payload []byte, projectID string, ttl time.Duration, urgent bool) error {
	req, err := pushRequest(ctx, n.vapid(), sub, pushContact(n.origin(projectID)), payload, ttl, urgent, n.now())
	if err != nil {
		return errPermanent{err}
	}
	resp, err := n.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the URL: endpoints are capabilities
		}
		if errors.Is(err, ErrPrivateAddress) {
			return errPermanent{err}
		}
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return errPermanent{ErrPushGone}
	case resp.StatusCode >= 500 || resp.StatusCode == 429:
		return fmt.Errorf("the push service answered %s", resp.Status)
	default:
		return errPermanent{fmt.Errorf("the push service answered %s", resp.Status)}
	}
}

// PushEnabled reports whether this notifier pushes to browsers.
func (n *Notifier) PushEnabled() bool { return n != nil && n.Push != nil && n.vapid() != nil }

// vapid is the VAPID key pushes are signed with.
func (n *Notifier) vapid() *VAPIDKey {
	n.vapidMu.RLock()
	defer n.vapidMu.RUnlock()
	return n.VAPID
}

// SetVAPID replaces the VAPID key (incident response made a new one): the
// browsers subscribed with the old one must subscribe again.
func (n *Notifier) SetVAPID(k *VAPIDKey) {
	n.vapidMu.Lock()
	n.VAPID = k
	n.vapidMu.Unlock()
}

// VAPIDPublic is the public VAPID key browsers subscribe with ("" when
// push is off).
func (n *Notifier) VAPIDPublic() string {
	if k := n.vapid(); k != nil {
		return k.Public
	}
	return ""
}

// push sends note to the browsers subscribed to its project's org, if it
// is one of PushEvents.
func (n *Notifier) push(ctx context.Context, note Notification) {
	if !n.PushEnabled() {
		return
	}
	org, ok := n.Push.ProjectOrg(note.Project.ID)
	if !ok {
		return
	}
	n.pushOrg(ctx, note, org)
}

// pushOrg pushes note to the browsers of org's members who want it: a
// task event to who answers for its task, and to those who chose every
// task. Planners get only what they can open (plannerMay).
func (n *Notifier) pushOrg(ctx context.Context, note Notification, org int64) {
	n.pushTo(ctx, note, org, nil)
}

// pushTo is pushOrg, to the users in only (nil: all of org's members).
func (n *Notifier) pushTo(ctx context.Context, note Notification, org int64, only map[int64]bool) {
	if !n.PushEnabled() || (!slices.Contains(PushEvents, note.Type) && note.Type != model.NotifyCard) || org == 0 {
		return
	}
	subs, err := n.Push.PushSubscriptionsForOrg(org)
	if err != nil {
		slog.Error("notifications: list push subscriptions", "org", org, "err", err)
		return
	}
	var actions []PushAction
	ttl := 24 * time.Hour
	if note.Type == model.NotifyPermission && note.Permission != nil {
		ttl = DefaultActionTTL // an approval that waits longer is likely answered or over
		// A question has no buttons: it is answered in Dash.
		if n.Actions != nil && !note.Permission.Question() {
			if n.Actions.TTL > 0 {
				ttl = n.Actions.TTL
			}
			exp := n.now().Add(ttl)
			actions = []PushAction{
				{Action: "allow", Title: "Approve", URL: ActionPath + n.Actions.Token(note.Permission.ID, "allow", exp)},
				{Action: "deny", Title: "Deny", URL: ActionPath + n.Actions.Token(note.Permission.ID, "deny", exp)},
			}
		}
	}
	payload, err := json.Marshal(pushPayload(note, actions))
	if err != nil {
		return
	}
	urgent := looks[note.Type].high
	want := map[int64]model.NotifySettings{}
	owners := n.taskOwners(note, org)
	rs := n.roles(org)
	for _, s := range subs {
		if only != nil && !only[s.UserID] {
			continue
		}
		if !plannerMay(note.Type) && rs.planner(s.UserID) {
			continue
		}
		if !n.wantsPush(want, s.UserID, org, note, owners) {
			continue
		}
		n.wg.Add(1)
		go func(s model.PushSubscription) {
			defer n.wg.Done()
			_ = n.deliverPush(ctx, s, payload, note.Project.ID, ttl, urgent, n.attempts())
		}(s)
	}
}

// deliverPush pushes payload to sub, with retries, and records how it
// went; a subscription the browser dropped is deleted.
func (n *Notifier) deliverPush(ctx context.Context, sub model.PushSubscription, payload []byte, projectID string, ttl time.Duration, urgent bool, attempts int) error {
	err := n.retry(ctx, attempts, func() error { return n.sendPush(ctx, sub, payload, projectID, ttl, urgent) })
	switch {
	case err == nil:
		metrics.PushDeliveries.Inc("ok")
	case errors.Is(err, ErrPushGone):
		metrics.PushDeliveries.Inc("gone")
		if derr := n.Push.DeletePushSubscription(sub.ID); derr != nil {
			slog.Error("notifications: delete push subscription", "subscription", sub.ID, "err", derr)
		}
		return err
	default:
		metrics.PushDeliveries.Inc("failed")
		host := ""
		if u, perr := url.Parse(sub.Endpoint); perr == nil {
			host = u.Hostname()
		}
		slog.Warn("push delivery failed", "subscription", sub.ID, "user", sub.UserID, "host", host, "err", err)
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if rerr := n.Push.RecordPushDelivery(sub.ID, n.now(), msg); rerr != nil {
		slog.Error("notifications: record push delivery", "subscription", sub.ID, "err", rerr)
	}
	return err
}

// TestPush pushes a test notification to sub once, now, and reports how
// it went.
func (n *Notifier) TestPush(ctx context.Context, sub model.PushSubscription) error {
	if !n.PushEnabled() {
		return errors.New("this Dash doesn't push notifications")
	}
	n.init()
	note := Notification{ID: newEventID(), Type: model.NotifyTest, Time: n.now().UTC(), Project: ProjectRef{Name: "Dash"},
		Message: "Notifications reach this device, even when Dash is closed."}
	payload, err := json.Marshal(pushPayload(note, nil))
	if err != nil {
		return err
	}
	return n.deliverPush(ctx, sub, payload, "", time.Hour, false, 1)
}
