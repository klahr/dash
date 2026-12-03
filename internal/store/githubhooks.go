package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/textutil"
)

// ---- GitHub webhooks (internal/ci, hooks.go) ----
//
// One row per organization and repository whose webhook the hub registered
// (or tried to): each org has its own webhook and secret. In the database only: the hook manager and the webhook endpoint read
// them. The secret is kept here and nowhere else, sealed with the hub's
// secret key (secrets.go).

const githubHookCols = `org_id, repo, hook_id, secret, url, state, reason, registered, last_delivery, last_ping, checked`

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func scanGitHubHook(row scanner) (model.GitHubHook, error) {
	var h model.GitHubHook
	var reg, del, ping, checked int64
	if err := row.Scan(&h.OrgID, &h.Repo, &h.HookID, &h.Secret, &h.URL, &h.State, &h.Reason, &reg, &del, &ping, &checked); err != nil {
		return h, err
	}
	h.Registered, h.LastDelivery, h.LastPing, h.Checked = fromMillis(reg), fromMillis(del), fromMillis(ping), fromMillis(checked)
	return h, nil
}

// scanGitHubHook reads a hook, its secret opened. One whose secret doesn't
// open (the secret key changed) comes back without it, Unreadable, its
// reason saying why: its deliveries are refused, and the hook manager
// registers it again (the same hook on GitHub, with a new secret).
func (s *Store) scanGitHubHook(row scanner) (model.GitHubHook, error) {
	h, err := scanGitHubHook(row)
	if err != nil {
		return h, err
	}
	if err := s.openOrMark(sealed{&h.Secret, githubHookContext(h.OrgID, h.Repo)}); err != nil {
		h.Unreadable = true
		h.Reason = "Dash can't read this webhook's secret, so it refuses its deliveries until it registers it again with a new one (" + err.Error() + ")"
	}
	return h, nil
}

// GitHubHook is the webhook org saved for repo (OWNER/REPO, any case), or
// ErrNotFound.
func (s *Store) GitHubHook(org int64, repo string) (model.GitHubHook, error) {
	h, err := s.scanGitHubHook(s.db.QueryRow("SELECT "+githubHookCols+" FROM github_hooks WHERE org_id = ? AND repo = ?", org, strings.ToLower(repo)))
	if errors.Is(err, sql.ErrNoRows) {
		return h, ErrNotFound
	}
	return h, err
}

// GitHubHooks are all the saved webhooks.
func (s *Store) GitHubHooks() ([]model.GitHubHook, error) {
	return queryAll(s.db, s.scanGitHubHook, "SELECT "+githubHookCols+" FROM github_hooks ORDER BY org_id, repo")
}

// PutGitHubHook saves h, replacing what was saved for its org and repository,
// except that the saved last delivery never goes back: a delivery noted
// (GitHubHookDelivered) after h was read, such as the answer to a ping still
// on its way, stays.
func (s *Store) PutGitHubHook(h model.GitHubHook) error {
	if h.Repo == "" {
		return errors.New("a GitHub hook needs a repository")
	}
	h.Reason = textutil.ClipNote(h.Reason, 500, "")
	secret, err := s.seal(h.Secret, githubHookContext(h.OrgID, h.Repo))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO github_hooks (`+githubHookCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (org_id, repo) DO UPDATE SET hook_id = excluded.hook_id, secret = excluded.secret, url = excluded.url,
		state = excluded.state, reason = excluded.reason, registered = excluded.registered,
		last_delivery = MAX(github_hooks.last_delivery, excluded.last_delivery), last_ping = excluded.last_ping, checked = excluded.checked`,
		h.OrgID, strings.ToLower(h.Repo), h.HookID, secret, h.URL, h.State, h.Reason,
		millis(h.Registered), millis(h.LastDelivery), millis(h.LastPing), millis(h.Checked))
	return err
}

// GitHubHookDelivered notes a signed delivery for org's webhook of repo at at.
func (s *Store) GitHubHookDelivered(org int64, repo string, at time.Time) error {
	_, err := s.db.Exec("UPDATE github_hooks SET last_delivery = ? WHERE org_id = ? AND repo = ?", millis(at), org, strings.ToLower(repo))
	return err
}

// DeleteGitHubHook forgets org's webhook of repo.
func (s *Store) DeleteGitHubHook(org int64, repo string) error {
	_, err := s.db.Exec("DELETE FROM github_hooks WHERE org_id = ? AND repo = ?", org, strings.ToLower(repo))
	return err
}
