-- The Incident page reads the audit log's few admin.lockdown.* and
-- admin.notice.* entries; by kind it finds them without walking back
-- through every sign-in.
CREATE INDEX IF NOT EXISTS auth_events_kind ON auth_events (kind, id);
