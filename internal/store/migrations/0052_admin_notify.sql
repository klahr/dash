-- A platform admin's choice of admin notifications (backups, new
-- accounts): settings is model.AdminNotifySettings as JSON, the events
-- they turned on or off. Per account, not per org: they are about the
-- server. No row: every event has its default.
CREATE TABLE IF NOT EXISTS admin_notify_settings (
	user_id    INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
	settings   TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
