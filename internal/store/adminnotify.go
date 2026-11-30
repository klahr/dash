package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/klahr/dash/internal/model"
)

// ---- Admin notifications ----
//
// What platform admins hear about the server (backups, new accounts): each
// admin's choices, and where their notifications go (their browsers and
// personal webhooks, in every org they are a member of).

// AdminNotifySettings returns user's admin notification choices (none
// saved: every event has its default).
func (s *Store) AdminNotifySettings(user int64) (model.AdminNotifySettings, error) {
	set := model.AdminNotifySettings{}
	var raw string
	err := s.db.QueryRow("SELECT settings FROM admin_notify_settings WHERE user_id = ?", user).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return set, nil
	}
	if err != nil {
		return set, err
	}
	_ = json.Unmarshal([]byte(raw), &set)
	if set == nil {
		set = model.AdminNotifySettings{}
	}
	return set, nil
}

// SaveAdminNotifySettings stores user's choices (checked first) and
// returns them.
func (s *Store) SaveAdminNotifySettings(user int64, set model.AdminNotifySettings, now time.Time) (model.AdminNotifySettings, error) {
	if set == nil {
		set = model.AdminNotifySettings{}
	}
	if err := set.Normalize(); err != nil {
		return set, err
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return set, err
	}
	if _, err := s.db.Exec(`INSERT INTO admin_notify_settings (user_id, settings, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET settings = excluded.settings, updated_at = excluded.updated_at`,
		user, string(raw), now.Unix()); err != nil {
		return set, err
	}
	return s.AdminNotifySettings(user)
}

// PlatformAdmins lists the enabled platform admins with their admin
// notification choices.
func (s *Store) PlatformAdmins() ([]model.AdminRecipient, error) {
	return queryAll(s.db, func(sc scanner) (model.AdminRecipient, error) {
		var r model.AdminRecipient
		var raw sql.NullString
		err := sc.Scan(&r.UserID, &r.Username, &r.Email, &raw)
		r.Settings = model.AdminNotifySettings{}
		if raw.Valid {
			_ = json.Unmarshal([]byte(raw.String), &r.Settings)
		}
		if r.Settings == nil {
			r.Settings = model.AdminNotifySettings{}
		}
		return r, err
	}, `SELECT u.id, u.username, COALESCE(u.email, ''), a.settings FROM users u
		LEFT JOIN admin_notify_settings a ON a.user_id = u.id
		WHERE u.is_platform_admin = 1 AND `+enabled("u.id")+` ORDER BY u.id`)
}

// UserPushSubscriptions returns user's browser subscriptions in every org
// they are still a member of.
func (s *Store) UserPushSubscriptions(user int64) ([]model.PushSubscription, error) {
	return s.queryPush(`SELECT `+pushCols+` FROM push_subscriptions p
		WHERE p.user_id = ? AND EXISTS (SELECT 1 FROM org_memberships m WHERE m.user_id = p.user_id AND m.org_id = p.org_id)
		ORDER BY p.created_at, p.id`, user)
}

// UserPersonalWebhooks returns user's personal webhooks in every org they
// are still a member of, secrets included.
func (s *Store) UserPersonalWebhooks(user int64) ([]model.Webhook, error) {
	return s.queryWebhooks(`SELECT `+webhookCols+` FROM webhooks w
		WHERE w.project_id = '' AND w.user_id = ?
			AND EXISTS (SELECT 1 FROM org_memberships m WHERE m.user_id = w.user_id AND m.org_id = w.org_id)
		ORDER BY w.created_at, w.id`, user)
}

// The account side, for the API (it reaches the store through Accounts).

func (a *Accounts) AdminNotifySettings(user int64) (model.AdminNotifySettings, error) {
	return a.s.AdminNotifySettings(user)
}

func (a *Accounts) SaveAdminNotifySettings(user int64, set model.AdminNotifySettings, now time.Time) (model.AdminNotifySettings, error) {
	return a.s.SaveAdminNotifySettings(user, set, now)
}
