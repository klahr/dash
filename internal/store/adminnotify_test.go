package store

import (
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
)

// Admin notifications reach enabled platform admins only, with their
// choices, on their browsers and personal webhooks in the orgs they are
// still in.
func TestAdminNotifyRecipients(t *testing.T) {
	t.Parallel()
	s, acc, admin, org1, org2 := tokenAccounts(t)
	bea := addMember(t, acc, admin, org1, "bea", RoleMember)
	cal := addMember(t, acc, admin, org1, "cal", RoleMember)
	if err := acc.SetPlatformAdmin(bea, true); err != nil {
		t.Fatal(err)
	}
	if err := acc.SetPlatformAdmin(cal, true); err != nil {
		t.Fatal(err)
	}
	if _, err := acc.SetDisabled(cal, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := s.SaveAdminNotifySettings(bea, model.AdminNotifySettings{"nope": true}, now); err == nil {
		t.Fatal("saved an unknown admin event")
	}
	set, err := s.SaveAdminNotifySettings(bea, model.AdminNotifySettings{model.NotifyBackupDone: true, model.NotifySignup: false}, now)
	if err != nil || !set[model.NotifyBackupDone] || set[model.NotifySignup] {
		t.Fatalf("saved %v, %v", set, err)
	}

	admins, err := s.PlatformAdmins()
	if err != nil {
		t.Fatal(err)
	}
	if len(admins) != 2 || admins[0].UserID != admin || admins[1].UserID != bea || admins[1].Email != "bea@example.com" {
		t.Fatalf("admins %+v (the disabled one and members left out)", admins)
	}
	if a := admins[0].Settings; !a.Wants(model.NotifyBackupFailed) || a.Wants(model.NotifyBackupDone) {
		t.Errorf("defaults %v", a)
	}
	if b := admins[1].Settings; !b.Wants(model.NotifyBackupDone) || b.Wants(model.NotifySignup) || !b.Wants(model.NotifyBackupFailed) {
		t.Errorf("bea's %v", b)
	}

	// Every org the admin is in; none of an org they left.
	for i, org := range []int64{org1, org2} {
		if _, err := s.SavePushSubscription(model.PushSubscription{UserID: admin, OrgID: org, Endpoint: "https://push.example.com/" + string(rune('a'+i)), P256dh: "k", Auth: "a"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateWebhook(model.Webhook{UserID: admin, OrgID: org, URL: "https://hooks.example.com/" + string(rune('a'+i)), Format: model.WebhookJSON, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateWebhook(model.Webhook{UserID: bea, OrgID: org1, URL: "https://hooks.example.com/bea", Format: model.WebhookJSON, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if subs, _ := s.UserPushSubscriptions(admin); len(subs) != 2 {
		t.Errorf("admin's browsers %+v", subs)
	}
	if hooks, _ := s.UserPersonalWebhooks(admin); len(hooks) != 2 {
		t.Errorf("admin's webhooks %+v", hooks)
	}
	if err := acc.RemoveMember(admin, org1, bea); err != nil {
		t.Fatal(err)
	}
	if hooks, _ := s.UserPersonalWebhooks(bea); len(hooks) != 0 {
		t.Errorf("a webhook of an org bea left: %+v", hooks)
	}
}
