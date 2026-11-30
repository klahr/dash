package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/klahr/dash/internal/mail"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/textutil"
)

// Admin notifications: news about the server (backups, new accounts), for
// its platform admins only. Each admin chooses which (model.AdminEvents,
// Account → Notifications → Admin); they reach the admin's browsers and
// personal webhooks in every org they are in, and their email when this
// Dash has SMTP. Like every delivery they run in the background: a backup
// or a signup never waits for one.

// AdminStore is a Store that knows the platform admins and where their
// notifications go. Without it, admin notifications go nowhere.
type AdminStore interface {
	PlatformAdmins() ([]model.AdminRecipient, error)
	UserPushSubscriptions(user int64) ([]model.PushSubscription, error)
	UserPersonalWebhooks(user int64) ([]model.Webhook, error)
}

// DefaultBackupFailedEvery limits backup.failed: a backup that keeps
// failing notifies at most this often.
const DefaultBackupFailedEvery = 6 * time.Hour

// BackupRef is the backup a backup.* event is about.
type BackupRef struct {
	// Path is the backup written (backup.done; a failed prune's too).
	Path string `json:"path,omitempty"`
	// Failures is how many backups in a row failed (backup.failed: so far;
	// backup.recovered: before this one worked), since Since.
	Failures int       `json:"failures,omitempty"`
	Since    time.Time `json:"since,omitzero"`
}

// AccountRef is the account a user.signup event is about.
type AccountRef struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email,omitempty"`
	// Org is the org it joined ("" if none), Via how it signed up:
	// "email", "google" or "invitation".
	Org string `json:"org,omitempty"`
	Via string `json:"via,omitempty"`
}

// backupStreak is where scheduled backups stand, for backup.failed's rate
// limit and the note that they work again.
type backupStreak struct {
	failures int
	since    time.Time
	told     time.Time // when backup.failed last notified (zero: never)
	toldNow  bool      // this streak's failure notified
}

// BackupResult is told how a scheduled backup went (store.ScheduleBackups):
// path is the backup written ("" if none), err why it failed (the write,
// the check or the prune). A failure notifies backup.failed at most every
// BackupFailedEvery; the first backup that works after a failure that
// notified notifies backup.recovered; each that works notifies
// backup.done. It never blocks.
func (n *Notifier) BackupResult(path string, err error) {
	n.init()
	now := n.now()
	every := n.BackupFailedEvery
	if every <= 0 {
		every = DefaultBackupFailedEvery
	}
	var notes []Notification
	n.adminMu.Lock()
	st := &n.backups
	if err != nil {
		if st.failures == 0 {
			st.since, st.toldNow = now, false
		}
		st.failures++
		if st.told.IsZero() || now.Sub(st.told) >= every {
			st.told, st.toldNow = now, true
			note := n.adminNote(model.NotifyBackupFailed, now, err.Error())
			note.Backup = &BackupRef{Path: path, Failures: st.failures, Since: st.since.UTC().Truncate(time.Second)}
			notes = append(notes, note)
		}
	} else {
		if st.failures > 0 && st.toldNow {
			note := n.adminNote(model.NotifyBackupRecovered, now,
				fmt.Sprintf("Backups work again, after %s since %s.", textutil.Count(st.failures, "failed backup", "failed backups"), st.since.UTC().Format(time.RFC3339)))
			note.Backup = &BackupRef{Path: path, Failures: st.failures, Since: st.since.UTC().Truncate(time.Second)}
			notes = append(notes, note)
		}
		st.failures, st.toldNow = 0, false
		note := n.adminNote(model.NotifyBackupDone, now, "")
		note.Backup = &BackupRef{Path: path}
		notes = append(notes, note)
	}
	n.adminMu.Unlock()
	for _, note := range notes {
		n.toAdmins(note)
	}
}

// Signup notifies that a new account was created (its address confirmed,
// or made by signing in with Google). It never blocks.
func (n *Notifier) Signup(a AccountRef) {
	n.init()
	note := n.adminNote(model.NotifySignup, n.now(), "")
	note.Account = &a
	if a.Org != "" {
		note.Message = "Joined " + a.Org
	}
	n.toAdmins(note)
}

func (n *Notifier) adminNote(kind model.NotifyEvent, now time.Time, msg string) Notification {
	return Notification{ID: newEventID(), Type: kind, Time: now.UTC().Truncate(time.Second), Message: msg, admin: true}
}

// toAdmins sends note, in the background, to every platform admin who
// wants it: their browsers, personal webhooks (each URL once) and email.
func (n *Notifier) toAdmins(note Notification) {
	as, ok := n.Store.(AdminStore)
	if !ok {
		return
	}
	ctx := n.context()
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		admins, err := as.PlatformAdmins()
		if err != nil {
			slog.Error("notifications: list platform admins", "err", err)
			return
		}
		for _, a := range admins {
			if !a.Settings.Wants(note.Type) {
				continue
			}
			n.adminPush(ctx, as, a, note)
			n.adminWebhooks(ctx, as, a, note)
			n.adminEmail(ctx, a, note)
		}
	}()
}

func (n *Notifier) adminPush(ctx context.Context, as AdminStore, a model.AdminRecipient, note Notification) {
	if !n.PushEnabled() {
		return
	}
	subs, err := as.UserPushSubscriptions(a.UserID)
	if err != nil {
		slog.Error("notifications: admin's push subscriptions", "user", a.UserID, "err", err)
		return
	}
	payload, err := json.Marshal(pushPayload(note, nil))
	if err != nil {
		return
	}
	urgent := looks[note.Type].high
	for _, s := range subs {
		n.wg.Add(1)
		go func(s model.PushSubscription) {
			defer n.wg.Done()
			_ = n.deliverPush(ctx, s, payload, "", 24*time.Hour, urgent, n.attempts())
		}(s)
	}
}

// adminWebhooks sends note to a's enabled personal webhooks, whatever
// project events they are set to: their admin settings chose it.
func (n *Notifier) adminWebhooks(ctx context.Context, as AdminStore, a model.AdminRecipient, note Notification) {
	hooks, err := as.UserPersonalWebhooks(a.UserID)
	if err != nil {
		slog.Error("notifications: admin's webhooks", "user", a.UserID, "err", err)
		return
	}
	sent := map[string]bool{}
	for _, w := range hooks {
		if !w.Enabled || sent[w.URL] {
			continue
		}
		sent[w.URL] = true
		n.wg.Add(1)
		go func(w model.Webhook) {
			defer n.wg.Done()
			_ = n.deliver(ctx, w, note, n.attempts())
		}(w)
	}
}

// adminEmail mails note to a, when this Dash has SMTP and a has an
// address; else nothing.
func (n *Notifier) adminEmail(ctx context.Context, a model.AdminRecipient, note Notification) {
	if n.Mail == nil || a.Email == "" {
		return
	}
	m := adminMessage(n.brandName(), n.origin(""), a, note)
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		err := n.retry(ctx, n.attempts(), func() error { return n.Mail.Send(ctx, m) })
		if err != nil {
			slog.Warn("admin notification email failed", "user", a.UserID, "event", note.Type, "err", err)
		}
	}()
}

func (n *Notifier) brandName() string {
	if n.Brand != "" {
		return n.Brand
	}
	return "Dash"
}

// adminMessage is note as an email to a.
func adminMessage(brand, origin string, a model.AdminRecipient, note Notification) mail.Message {
	before := []string{note.Head() + ": " + note.subject()}
	if note.Message != "" {
		before = append(before, note.Message)
	}
	nt := mail.Notice{
		Brand: brand, Title: note.Head(), Greeting: "Hello " + a.Username + ",", Before: before,
		After: []string{"You get this as a platform admin of " + brand + ". Choose which of these you get in Account → Notifications → Admin."},
	}
	if origin != "" {
		nt.Action, nt.URL = "Open "+brand, origin+"/"
	}
	return nt.Message(a.Email, "["+brand+"] "+oneLine(note.Head()+": "+note.subject(), 150))
}

// adminSubject is what an admin event is about.
func (n Notification) adminSubject() string {
	switch {
	case n.Account != nil:
		s := n.Account.Username
		if n.Account.Email != "" && n.Account.Email != n.Account.Username {
			s += " (" + n.Account.Email + ")"
		}
		return s
	case n.Backup != nil && n.Backup.Path != "" && n.Type == model.NotifyBackupDone:
		return filepath.Base(n.Backup.Path)
	case n.Backup != nil && n.Backup.Failures > 1 && n.Type == model.NotifyBackupFailed:
		return fmt.Sprintf("%d in a row", n.Backup.Failures)
	}
	return "Scheduled backup"
}
