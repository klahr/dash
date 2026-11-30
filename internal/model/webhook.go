package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/netutil"
)

// NotifyEvent is something a project's outgoing webhooks can be told about:
// the same moments the web app notifies the user of.
type NotifyEvent string

const (
	NotifyReview     NotifyEvent = "task.review"       // a task is ready for review
	NotifyFailed     NotifyEvent = "task.failed"       // a task failed
	NotifyMerged     NotifyEvent = "task.merged"       // a task's work landed
	NotifyPermission NotifyEvent = "permission.needed" // Claude waits for a tool approval
	NotifyBuild      NotifyEvent = "build.failing"     // GitHub Actions started failing on the default branch
	NotifyBehind     NotifyEvent = "checkout.behind"   // a runner's checkout was left behind origin (local changes or commits)
	NotifyDisk       NotifyEvent = "runner.disk"       // a runner's free disk space fell below its threshold
	NotifyGoal       NotifyEvent = "goal.attention"    // a goal waits for the user, is done or ran out of budget
	NotifyIssue      NotifyEvent = "issue.new"         // a scan or Claude reported a new issue
	NotifyDeploy     NotifyEvent = "deploy.failed"     // a deploy failed (its scripts or its checks)
	NotifySpend      NotifyEvent = "spend.warning"     // a task or project reached 80% of a spending cap
	NotifyTest       NotifyEvent = "webhook.test"      // the settings' "Send test" button
	// NotifyCard is news of a Planning card for the people it concerns:
	// they were mentioned in a comment or added to its members, or the
	// work linked to it is ready for review, failed or merged. It is
	// pushed only (NotifySettings.Cards), never sent to webhooks.
	NotifyCard NotifyEvent = "card.activity"
	// NotifySummary is a user's daily or weekly summary. A webhook gets it
	// when the user chose it as a summary destination, whatever its events.
	NotifySummary NotifyEvent = "summary"

	// Admin events are about the server, not a project: they go to platform
	// admins only, each as their admin settings say (AdminEvents).
	NotifyBackupDone      NotifyEvent = "backup.done"      // a scheduled backup was written
	NotifyBackupFailed    NotifyEvent = "backup.failed"    // a scheduled backup failed (written, checked or pruned)
	NotifyBackupRecovered NotifyEvent = "backup.recovered" // backups work again after failing
	NotifySignup          NotifyEvent = "user.signup"      // a new account was created
)

// AdminEvent is one choice in the platform admins' notification settings:
// an event, and whether it is on for an admin who hasn't chosen.
type AdminEvent struct {
	Event   NotifyEvent `json:"event"`
	Label   string      `json:"label"`
	Default bool        `json:"default"`
	// Also are events that follow this one's setting (a failure streak's
	// end follows the failures).
	Also []NotifyEvent `json:"-"`
}

// AdminEvents are the events platform admins can be notified of, in
// display order, with their defaults. A new admin event is added here.
var AdminEvents = []AdminEvent{
	{Event: NotifyBackupFailed, Label: "A scheduled backup fails, and when backups work again", Default: true, Also: []NotifyEvent{NotifyBackupRecovered}},
	{Event: NotifyBackupDone, Label: "A scheduled backup is written", Default: false},
	{Event: NotifySignup, Label: "A new account signs up", Default: true},
}

// AdminChoice is the admin setting ev follows, and whether ev is an admin
// event at all.
func AdminChoice(ev NotifyEvent) (AdminEvent, bool) {
	for _, a := range AdminEvents {
		if a.Event == ev || slices.Contains(a.Also, ev) {
			return a, true
		}
	}
	return AdminEvent{}, false
}

// NotifyEvents are the events a webhook can subscribe to, in display order.
// NotifyBehind and NotifyIssue are never on unless chosen (see
// DefaultNotifyEvents).
var NotifyEvents = []NotifyEvent{NotifyReview, NotifyFailed, NotifyMerged, NotifyPermission, NotifyGoal, NotifyIssue, NotifyBuild, NotifyDeploy, NotifyDisk, NotifySpend, NotifyBehind}

// DefaultNotifyEvents are a new webhook's events: all but NotifyBehind,
// which only matters to whoever sits at a runner, and NotifyIssue, which
// can be many at once after a scan: both are opt-in.
var DefaultNotifyEvents = []NotifyEvent{NotifyReview, NotifyFailed, NotifyMerged, NotifyPermission, NotifyGoal, NotifyBuild, NotifyDeploy, NotifyDisk, NotifySpend}

// Webhook formats: how a delivery is shaped for the receiving service.
const (
	WebhookJSON  = "json"  // generic JSON, signed with the webhook's secret
	WebhookSlack = "slack" // Slack incoming webhook
	WebhookNtfy  = "ntfy"  // ntfy topic URL
)

// WebhookFormats are the supported formats.
var WebhookFormats = []string{WebhookJSON, WebhookSlack, WebhookNtfy}

// Webhook is an outgoing notification target: a project's (ProjectID), or
// a person's (UserID, OrgID: told about every project of that org while
// they are a member of it).
type Webhook struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"` // "" for a personal webhook
	// UserID and OrgID are a personal webhook's owner and org (0 for a
	// project's).
	UserID  int64         `json:"user_id,omitempty"`
	OrgID   int64         `json:"-"`
	Name    string        `json:"name,omitempty"`
	URL     string        `json:"url"`
	Format  string        `json:"format"`
	Events  []NotifyEvent `json:"events"`
	Enabled bool          `json:"enabled"`
	// Secret signs generic JSON deliveries. It is shown once, when the
	// webhook is made or the secret rotated; never in lists.
	Secret string `json:"-"`
	// Token is an optional access token sent as "Authorization: Bearer"
	// (ntfy servers that need one). Write-only: HasToken tells it is set.
	Token    string `json:"-"`
	HasToken bool   `json:"has_token"`
	// Unreadable: the stored secret or token didn't open with the hub's
	// secret key; Secret and Token are empty and nothing is sent.
	Unreadable bool      `json:"-"`
	CreatedAt  time.Time `json:"created_at"`

	// The last delivery: when, of what event, and its error ("" = it
	// went through).
	LastAt    time.Time   `json:"last_at,omitzero"`
	LastEvent NotifyEvent `json:"last_event,omitempty"`
	LastError string      `json:"last_error,omitempty"`
}

// Personal reports whether w is a person's, not a project's.
func (w Webhook) Personal() bool { return w.ProjectID == "" }

// Wants reports whether w is on and subscribed to ev. Tests always go out.
func (w Webhook) Wants(ev NotifyEvent) bool {
	return w.Enabled && (ev == NotifyTest || slices.Contains(w.Events, ev))
}

// Normalize trims w's fields and checks them.
func (w *Webhook) Normalize() error {
	w.Name = strings.TrimSpace(w.Name)
	w.URL = strings.TrimSpace(w.URL)
	w.Token = strings.TrimSpace(w.Token)
	if len(w.Name) > 100 {
		return errors.New("webhook name: up to 100 characters")
	}
	if !slices.Contains(WebhookFormats, w.Format) {
		return fmt.Errorf("webhook format must be one of %s", strings.Join(WebhookFormats, ", "))
	}
	if len(w.URL) > 2000 {
		return errors.New("webhook URL is too long")
	}
	u, ok := netutil.IsWebURL(w.URL, true)
	if !ok {
		return errors.New("webhook URL must be an http(s) URL")
	}
	if u.User != nil {
		return errors.New("webhook URL must not contain a user name or password")
	}
	var evs []NotifyEvent
	for _, e := range w.Events {
		if !slices.Contains(NotifyEvents, e) {
			return fmt.Errorf("unknown webhook event %q", e)
		}
		if !slices.Contains(evs, e) {
			evs = append(evs, e)
		}
	}
	w.Events = evs
	if w.Events == nil {
		w.Events = []NotifyEvent{}
	}
	w.HasToken = w.Token != ""
	return nil
}

// WebhookDelivery is one delivery of a notification to a webhook, as its
// history keeps it.
type WebhookDelivery struct {
	ID        int64       `json:"id"`
	WebhookID string      `json:"webhook_id"`
	At        time.Time   `json:"at"`
	Event     NotifyEvent `json:"event"`
	// Delivery is the notification's id, as the Dash-Delivery header sent it.
	Delivery string `json:"delivery,omitempty"`
	// The project and task (or other subject) it was about, named as they
	// were then.
	ProjectID string `json:"project_id,omitempty"`
	Project   string `json:"project,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Attempts  int    `json:"attempts"`
	// Status is the HTTP status of the last attempt (0: no answer).
	Status     int   `json:"status,omitempty"`
	DurationMS int64 `json:"duration_ms"`
	// Error is why it failed ("" = it went through).
	Error string `json:"error,omitempty"`
}
