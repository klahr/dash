package gitops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/klahr/dash/internal/textutil"
)

// The protocols a runner clones, fetches and pushes GitHub repositories
// over (dash runner -github-protocol). SSH uses the computer's SSH keys
// (ssh-agent, ~/.ssh); HTTPS needs credentials for private repositories,
// which Dash's own git commands get from gh when it is logged in (see
// ghCredentialEnv), or from the user's git credential helper. Auto, the
// default, tries SSH and falls back to HTTPS with gh's login (see
// PickCloneRemote).
const (
	ProtocolSSH   = "ssh"
	ProtocolHTTPS = "https"
	ProtocolAuto  = "auto"
)

// ParseGitHubProtocol checks a -github-protocol value: "" is ProtocolAuto.
func ParseGitHubProtocol(s string) (string, error) {
	switch p := strings.ToLower(strings.TrimSpace(s)); p {
	case "", ProtocolAuto:
		return ProtocolAuto, nil
	case ProtocolSSH:
		return ProtocolSSH, nil
	case ProtocolHTTPS:
		return ProtocolHTTPS, nil
	default:
		return "", fmt.Errorf("unknown GitHub protocol %q: use auto, ssh or https", s)
	}
}

// GitHubOwnerRepo is "OWNER/REPO" for a github.com remote in any form
// (https://, ssh://, git@github.com:…), else "".
func GitHubOwnerRepo(remote string) string {
	name, ok := strings.CutPrefix(RepoName(remote), "github.com/")
	if !ok {
		return ""
	}
	return name
}

// GitHubRemote is the URL of the GitHub repository OWNER/REPO over
// protocol: https://github.com/OWNER/REPO.git for ProtocolHTTPS, else
// (ProtocolSSH, ProtocolAuto, "") git@github.com:OWNER/REPO.git.
func GitHubRemote(ownerRepo, protocol string) string {
	ownerRepo = strings.TrimSuffix(strings.Trim(strings.TrimSpace(ownerRepo), "/"), ".git")
	if protocol == ProtocolHTTPS {
		return "https://github.com/" + ownerRepo + ".git"
	}
	return "git@github.com:" + ownerRepo + ".git"
}

// CloneRemote is the URL a runner clones a project from: override (the
// project's own remote URL) as it is when set; else remote, rebuilt for
// protocol when it is a GitHub repository (over SSH for ProtocolAuto: see
// PickCloneRemote for its fallback); else remote as it is.
func CloneRemote(remote, override, protocol string) string {
	if o := strings.TrimSpace(override); o != "" {
		return o
	}
	if name := GitHubOwnerRepo(remote); name != "" {
		return GitHubRemote(name, protocol)
	}
	return strings.TrimSpace(remote)
}

// RemoteProtocol names the transport remote uses: "ssh", "https", "file",
// or the URL's scheme.
func RemoteProtocol(remote string) string {
	r := strings.TrimSpace(remote)
	if i := strings.Index(r, "://"); i > 0 {
		return strings.ToLower(r[:i])
	}
	if scpRemoteRe.MatchString(r) {
		return ProtocolSSH
	}
	return "file"
}

// AccessError is a remote this computer can't read: no SSH key the host
// accepts, no HTTPS credentials, a repository that doesn't exist.
type AccessError struct {
	Runner   string // this computer's name
	Repo     string // OWNER/REPO, or the URL when it isn't GitHub's
	Host     string // the remote's host ("github.com" for GitHub's); see remoteHost
	Protocol string // see RemoteProtocol
	Detail   string // a summary of git's output
}

func (e *AccessError) Error() string {
	who := "this runner"
	if e.Runner != "" {
		who = "runner " + e.Runner
	}
	msg := fmt.Sprintf("%s cannot access %s over %s", who, e.Repo, e.Protocol)
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if e.Host != "github.com" {
		// gh and -github-protocol only help with GitHub's repositories.
		switch host := cmp.Or(e.Host, "this host"); e.Protocol {
		case ProtocolSSH:
			msg += fmt.Sprintf(" (check that this computer's SSH key is accepted by %s, and that %s is in ~/.ssh/known_hosts)", host, host)
		case ProtocolHTTPS, "http":
			msg += fmt.Sprintf(" (check this computer's git credentials for %s, e.g. its credential helper)", host)
		}
		return msg
	}
	switch e.Protocol {
	case ProtocolSSH:
		if strings.Contains(e.Detail, "Host key verification failed") {
			msg += " (the github.com host key in ~/.ssh/known_hosts doesn't match GitHub's, e.g. it predates GitHub's 2023 RSA key rotation: remove it with `ssh-keygen -R github.com`, then run `ssh -T git@github.com` to trust the current key, or start the runner with -github-protocol=https)"
		} else {
			msg += " (check this computer's SSH key with `ssh -T git@github.com`, or start the runner with -github-protocol=https)"
		}
	case ProtocolHTTPS:
		msg += " (log in with `gh auth login`, or start the runner with -github-protocol=ssh)"
	}
	return msg
}

// AutoAccessError is a GitHub repository a runner with ProtocolAuto could
// read neither over SSH nor over HTTPS with gh's login.
type AutoAccessError struct {
	Runner string // this computer's name
	Repo   string // OWNER/REPO
	SSH    string // why SSH failed
	HTTPS  string // why HTTPS failed (gh missing or logged out, or git's output)
}

func (e *AutoAccessError) Error() string {
	who := "this runner"
	if e.Runner != "" {
		who = "runner " + e.Runner
	}
	return fmt.Sprintf("%s cannot access %s over SSH or HTTPS: SSH: %s; HTTPS: %s"+
		" (fix SSH, checking with `ssh -T git@github.com`, or install the GitHub CLI and run `gh auth login`)",
		who, e.Repo, orUnknown(e.SSH), orUnknown(e.HTTPS))
}

func orUnknown(s string) string {
	if s == "" {
		return "failed"
	}
	return s
}

// PickCloneRemote is the URL a runner clones a project from, checked with
// CheckAccess: CloneRemote's, except that for ProtocolAuto, a GitHub
// remote and no override, a repository SSH can't read is cloned over HTTPS
// when gh is installed and logged in (its login is then git's credentials:
// see ghCredentialEnv). Reading neither way is an *AutoAccessError.
func (g *Git) PickCloneRemote(ctx context.Context, projectID, runner, remote, override, protocol string) (string, error) {
	return pickCloneRemote(remote, override, protocol, runner,
		func(u string) error { return g.CheckAccess(ctx, projectID, runner, u) },
		func() error { return g.GhLoggedIn(ctx) })
}

// pickCloneRemote is PickCloneRemote's decision: check tells whether a URL
// can be read, ghReady whether gh can lend HTTPS its login.
func pickCloneRemote(remote, override, protocol, runner string, check func(string) error, ghReady func() error) (string, error) {
	u := CloneRemote(remote, override, protocol)
	name := GitHubOwnerRepo(remote)
	if protocol != ProtocolAuto || strings.TrimSpace(override) != "" || name == "" {
		return u, check(u)
	}
	sshErr := check(u)
	if sshErr == nil {
		return u, nil
	}
	var ae *AccessError
	if !errors.As(sshErr, &ae) {
		return "", sshErr // cancelled, or a URL CheckRemote refuses
	}
	auto := &AutoAccessError{Runner: runner, Repo: name, SSH: ae.Detail}
	if err := ghReady(); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		auto.HTTPS = err.Error()
		return "", auto
	}
	https := GitHubRemote(name, ProtocolHTTPS)
	httpsErr := check(https)
	if httpsErr == nil {
		return https, nil
	}
	if !errors.As(httpsErr, &ae) {
		return "", httpsErr
	}
	auto.HTTPS = ae.Detail
	return "", auto
}

// GhLoggedIn says why gh can't give git credentials for github.com: not
// installed, or not logged in. Nil when it can.
func (g *Git) GhLoggedIn(ctx context.Context) error {
	if !g.HasGh() {
		return errors.New("gh isn't installed (install the GitHub CLI and run `gh auth login`)")
	}
	if _, err := g.ghQuiet(ctx, "", "", "auth", "status", "--hostname", "github.com"); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("gh isn't logged in (run `gh auth login`)")
	}
	return nil
}

// CheckAccess runs `git ls-remote` on remote (checked with CheckRemote)
// without prompting for anything (no terminal prompt; ssh in batch mode),
// so that a clone that would fail fails with an AccessError naming runner,
// the repository and the protocol. An empty repository has no refs, and
// passes.
func (g *Git) CheckAccess(ctx context.Context, projectID, runner, remote string) error {
	remote = strings.TrimSpace(remote)
	if err := CheckRemote(remote); err != nil {
		return err
	}
	args := append(transportArgs(), "ls-remote", "--", remote)
	out, err := g.exec(ctx, runOpts{env: batchSSHEnv()}, projectID, "", "git", args...)
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ctx.Err()
	}
	repo := GitHubOwnerRepo(remote)
	if repo == "" {
		repo = RedactRemote(remote)
	}
	return &AccessError{Runner: runner, Repo: repo, Host: remoteHost(remote), Protocol: RemoteProtocol(remote), Detail: summarizeGitOutput(out)}
}

// remoteHost is the host of a URL or scp-style (user@host:path) remote,
// "github.com" for any of GitHub's (ssh.github.com included), else "".
func remoteHost(remote string) string {
	if GitHubOwnerRepo(remote) != "" {
		return "github.com"
	}
	r := strings.TrimSpace(remote)
	if strings.Contains(r, "://") {
		if u, err := url.Parse(r); err == nil {
			return strings.ToLower(u.Hostname())
		}
		return ""
	}
	if scpRemoteRe.MatchString(r) {
		_, after, _ := strings.Cut(r, "@")
		host, _, _ := strings.Cut(after, ":")
		return strings.ToLower(host)
	}
	return ""
}

// batchSSHEnv makes ssh fail rather than ask (for a passphrase or a
// password), and trust a host it has never seen (accept-new) while still
// rejecting a host whose key changed: GIT_SSH_COMMAND with -o BatchMode=yes
// -o StrictHostKeyChecking=accept-new, after the user's own GIT_SSH_COMMAND
// when they set one (ssh keeps an option's first value, so theirs win).
func batchSSHEnv() []string {
	ssh := strings.TrimSpace(os.Getenv("GIT_SSH_COMMAND"))
	if ssh == "" {
		ssh = "ssh"
	}
	return []string{"GIT_SSH_COMMAND=" + ssh + " -o BatchMode=yes -o StrictHostKeyChecking=accept-new"}
}

// transportArgs allow git only network transports: no ext:: or fd::
// (which run commands), nor file:// and local paths unless
// AllowLocalRemotes.
func transportArgs() []string {
	args := []string{"-c", "protocol.ext.allow=never", "-c", "protocol.fd.allow=never"}
	if !AllowLocalRemotes {
		args = append(args, "-c", "protocol.file.allow=never")
	}
	return args
}

// summarizeGitOutput keeps what says why git failed: its non-empty lines,
// joined, without ssh's boilerplate, and at most maxDetail bytes.
func summarizeGitOutput(out string) string {
	const maxDetail = 300
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case l == "",
			strings.HasPrefix(l, "Please make sure you have the correct access rights"),
			l == "and the repository exists.":
			continue
		}
		keep = append(keep, l)
	}
	return textutil.Clip(strings.Join(keep, "; "), maxDetail)
}

// RedactRemote drops the user info of a URL remote (an https token, given
// as the user name or the password, or any password); scp-style remotes
// (git@host:path) carry no secret and stay as they are.
func RedactRemote(remote string) string {
	u, err := url.Parse(remote)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User == nil {
		return remote
	}
	if _, secret := u.User.Password(); secret || u.Scheme == "http" || u.Scheme == "https" {
		u.User = nil
	}
	return u.String()
}
