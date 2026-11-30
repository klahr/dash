package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klahr/dash/internal/mail"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
)

// The hub's store is where admin notifications find the admins.
var _ AdminStore = (*store.Store)(nil)

// adminStore is a fakeStore that knows platform admins and their
// personal webhooks.
type adminStore struct {
	*fakeStore
	admins []model.AdminRecipient
	hooks  map[int64][]model.Webhook
}

func (a *adminStore) PlatformAdmins() ([]model.AdminRecipient, error) { return a.admins, nil }
func (a *adminStore) UserPushSubscriptions(int64) ([]model.PushSubscription, error) {
	return nil, nil
}
func (a *adminStore) UserPersonalWebhooks(user int64) ([]model.Webhook, error) {
	return a.hooks[user], nil
}

// mailbox is a mail.Sender that keeps what it sends.
type mailbox struct {
	mu   sync.Mutex
	sent []mail.Message
}

func (m *mailbox) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return nil
}

func (m *mailbox) to() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, s := range m.sent {
		out = append(out, s.To)
	}
	return out
}

func hook(id, url string, enabled bool, events ...model.NotifyEvent) model.Webhook {
	return model.Webhook{ID: id, URL: url, Format: model.WebhookJSON, Enabled: enabled, Events: events, Secret: "s"}
}

// adminSetup is a notifier whose admins are ann (defaults, two webhooks to
// one URL and a paused one, an address) and bob (backups written on,
// failures off, no address).
func adminSetup(t *testing.T) (*Notifier, *receiver, *receiver, *mailbox) {
	t.Helper()
	annHook, bobHook := newReceiver(t), newReceiver(t)
	n, fs, _ := setup(t)
	as := &adminStore{fakeStore: fs,
		admins: []model.AdminRecipient{
			{UserID: 1, Username: "ann", Email: "ann@example.com", Settings: model.AdminNotifySettings{}},
			{UserID: 2, Username: "bob", Settings: model.AdminNotifySettings{model.NotifyBackupDone: true, model.NotifyBackupFailed: false}},
		},
		hooks: map[int64][]model.Webhook{
			// Personal webhooks get admin events whatever project events they're set to.
			1: {hook("a1", annHook.URL, true, model.NotifyReview), hook("a2", annHook.URL, true), hook("a3", bobHook.URL, false)},
			2: {hook("b1", bobHook.URL, true)},
		}}
	n.Store = as
	mb := &mailbox{}
	n.Mail, n.Brand = mb, "Dash"
	return n, annHook, bobHook, mb
}

func TestAdminSignupRecipients(t *testing.T) {
	n, ann, bob, mb := adminSetup(t)
	n.Signup(AccountRef{ID: 7, Username: "carol", Email: "carol@example.com", Org: "Carol's workspace", Via: "email"})
	n.wg.Wait()
	if got := ann.events(); !slices.Equal(got, []string{"user.signup"}) {
		t.Errorf("ann's webhook got %v, want one user.signup (one URL, the paused hook skipped)", got)
	}
	if got := bob.events(); !slices.Equal(got, []string{"user.signup"}) {
		t.Errorf("bob's webhook got %v", got)
	}
	var p struct {
		Account AccountRef `json:"account"`
		Message string     `json:"message"`
	}
	_ = json.Unmarshal([]byte(ann.bodies[0]), &p)
	if p.Account.Username != "carol" || p.Account.Email != "carol@example.com" || p.Account.Org != "Carol's workspace" || p.Account.Via != "email" {
		t.Errorf("payload %s", ann.bodies[0])
	}
	// Email to admins with an address only.
	if got := mb.to(); !slices.Equal(got, []string{"ann@example.com"}) {
		t.Errorf("mailed %v", got)
	}
	m := mb.sent[0]
	if !strings.Contains(m.Subject, "New account: carol (carol@example.com)") || !strings.Contains(m.Body, "Joined Carol's workspace") ||
		!strings.Contains(m.Body, "Hello ann,") || !strings.Contains(m.Body, "https://dash.example.com/") {
		t.Errorf("email %q\n%s", m.Subject, m.Body)
	}
}

// No SMTP: no email, the rest goes as before.
func TestAdminNoMail(t *testing.T) {
	n, ann, _, _ := adminSetup(t)
	n.Mail = nil
	n.Signup(AccountRef{ID: 7, Username: "carol"})
	n.wg.Wait()
	if len(ann.events()) != 1 {
		t.Fatalf("webhook got %v", ann.events())
	}
}

// A store without platform admins sends nothing (and doesn't panic).
func TestAdminWithoutAdminStore(t *testing.T) {
	r := newReceiver(t)
	n, _, _ := setup(t, model.Webhook{ID: "a", ProjectID: "p1", URL: r.URL, Format: model.WebhookJSON, Enabled: true, Events: model.NotifyEvents, Secret: "s"})
	n.Signup(AccountRef{ID: 7, Username: "carol"})
	n.BackupResult("", errors.New("disk full"))
	n.wg.Wait()
	if len(r.events()) != 0 {
		t.Fatalf("a project's webhook got admin events: %v", r.events())
	}
}

func TestBackupFailedRateLimit(t *testing.T) {
	n, ann, bob, mb := adminSetup(t)
	now := t0
	n.Now = func() time.Time { return now }
	step := func(d time.Duration, err error) {
		now = now.Add(d)
		path := "/backups/dash-x.db"
		if err != nil {
			path = ""
		}
		n.BackupResult(path, err)
		n.wg.Wait()
	}
	step(0, errors.New("disk full"))
	if got := ann.events(); !slices.Equal(got, []string{"backup.failed"}) {
		t.Fatalf("ann got %v, want backup.failed", got)
	}
	if len(bob.events()) != 0 {
		t.Fatalf("bob turned failures off, got %v", bob.events())
	}
	if !strings.Contains(ann.bodies[0], "disk full") {
		t.Errorf("no error in %s", ann.bodies[0])
	}
	step(time.Hour, errors.New("disk full"))
	step(time.Hour, errors.New("disk full"))
	if got := ann.events(); len(got) != 1 {
		t.Fatalf("failures within %v notified again: %v", DefaultBackupFailedEvery, got)
	}
	step(DefaultBackupFailedEvery, errors.New("still full"))
	if got := ann.events(); len(got) != 2 {
		t.Fatalf("a failure hours later: %v", got)
	}
	var p struct {
		Backup BackupRef `json:"backup"`
	}
	_ = json.Unmarshal([]byte(ann.bodies[1]), &p)
	if p.Backup.Failures != 4 || !p.Backup.Since.Equal(t0) {
		t.Errorf("backup %+v, want 4 failures since %v", p.Backup, t0)
	}
	// It works again: one note (to who hears of failures), and backup.done
	// to who turned that on.
	step(time.Hour, nil)
	if got := ann.events(); !slices.Equal(got[2:], []string{"backup.recovered"}) {
		t.Fatalf("ann got %v after a backup that worked", got)
	}
	if got := bob.events(); !slices.Equal(got, []string{"backup.done"}) {
		t.Fatalf("bob got %v, want backup.done", got)
	}
	step(time.Hour, nil)
	if got := ann.events(); len(got) != 3 {
		t.Fatalf("a second backup that worked: %v", got)
	}
	// A failure soon after the last notified one waits; so the next backup
	// that works has no streak to end.
	step(time.Hour, errors.New("disk full"))
	step(time.Hour, nil)
	if got := ann.events(); len(got) != 3 {
		t.Fatalf("a failure within the limit, then recovery: %v", got)
	}
	if got := mb.to(); len(got) != 3 {
		t.Errorf("ann mailed %d times, want 3 (failed twice, recovered)", len(got))
	}
}

func TestAdminFormats(t *testing.T) {
	signup := Notification{ID: "evt_1", Type: model.NotifySignup, Time: t0, admin: true, Message: "Joined Acme",
		Account: &AccountRef{ID: 7, Username: "carol", Email: "carol@example.com", Org: "Acme", Via: "google"}}
	failed := Notification{ID: "evt_2", Type: model.NotifyBackupFailed, Time: t0, admin: true, Message: "check backup: database disk image is malformed",
		Backup: &BackupRef{Failures: 3, Since: t0}}
	done := Notification{ID: "evt_3", Type: model.NotifyBackupDone, Time: t0, admin: true, Backup: &BackupRef{Path: "/var/backups/dash-20261108T120000Z.db"}}

	// Generic JSON: the event, and what it is about; no project.
	req, err := request(context.Background(), model.Webhook{URL: "https://example.com/h", Format: model.WebhookJSON, Secret: "s"}, signup, t0, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(req.Body)
	var got map[string]any
	_ = json.Unmarshal(body, &got)
	acc, _ := got["account"].(map[string]any)
	if got["type"] != "user.signup" || got["project"] != nil || acc["username"] != "carol" || acc["email"] != "carol@example.com" || acc["org"] != "Acme" {
		t.Errorf("json %s", body)
	}
	if req.Header.Get("Dash-Event") != "user.signup" {
		t.Errorf("Dash-Event %q", req.Header.Get("Dash-Event"))
	}

	// Slack.
	if got := slackText(signup); got != ":bust_in_silhouette: *New account* · carol (carol@example.com)\n>Joined Acme" {
		t.Errorf("slack signup %q", got)
	}
	if got := slackText(failed); !strings.HasPrefix(got, ":warning: *Backup failed* · 3 in a row\n>check backup") {
		t.Errorf("slack failed %q", got)
	}
	if got := slackText(done); got != ":package: *Backup written* · dash-20261108T120000Z.db" {
		t.Errorf("slack done %q", got)
	}

	// ntfy: no project in the title, failures urgent.
	req, err = request(context.Background(), model.Webhook{URL: "https://ntfy.example.com/dash", Format: model.WebhookNtfy}, failed, t0, nil)
	if err != nil {
		t.Fatal(err)
	}
	title, _ := new(mime.WordDecoder).DecodeHeader(req.Header.Get("Title"))
	body, _ = io.ReadAll(req.Body)
	if title != "Backup failed" || req.Header.Get("Priority") != "high" || req.Header.Get("Tags") != "warning" ||
		string(body) != "3 in a row\ncheck backup: database disk image is malformed" {
		t.Errorf("ntfy title %q, headers %v, body %q", title, req.Header, body)
	}

	// Push: Dash's own icon, backups replace each other.
	if p := pushPayload(failed, nil); p.Title != "Backup failed: 3 in a row" || p.Tag != "dash-backup" || p.URL != "/" || p.Initial != "" {
		t.Errorf("push %+v", p)
	}
	if p := pushPayload(signup, nil); p.Title != "New account: carol (carol@example.com)" || p.Body != "Joined Acme" {
		t.Errorf("push %+v", p)
	}
}
