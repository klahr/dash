package api

// Deploy triggers: an environment that deploys on its own
// (model.Environment.AutoDeploy) deploys each new candidate of its source
// besides someone pressing Deploy: each merge to the default branch (a task
// merged, here or on GitHub) with source main; each release tag Dash
// pushes, once its release build passed, with source releases; each deploy
// that goes live on the environment it promotes from, with source promote.
// A triggered deploy goes through what a manual one does: the queue,
// approvals, requirements and freezes. It is recorded with what started it
// (Trigger, TriggerRef: the task, the tag or the deploy promoted) and who,
// when someone did (the one who tagged; a merge or a promotion is Dash's).
//
// Only the Dash that keeps the deploy records triggers: a hub, or a Dash
// that isn't a runner of one (never a runner, for its hub's projects).

import (
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/release"
)

// mergeWatch remembers which tasks were merged already, so only a task
// that becomes merged triggers deploys (once).
type mergeWatch struct {
	mu     sync.Mutex
	merged map[string]bool
	primed bool
}

// primeMerges notes the tasks merged before Dash started: they deploy
// nothing now.
func (s *Server) primeMerges() {
	w := &s.merged
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.merged == nil {
		w.merged = map[string]bool{}
	}
	for _, t := range s.Store.ListTodos("", model.StatusMerged) {
		w.merged[t.ID] = true
	}
	w.primed = true
}

// ObserveDeploys is fed every store event: a task newly merged deploys to
// the environments of its project that deploy on merge. The store
// publishes holding its lock, so the deploys are queued from another
// goroutine.
func (s *Server) ObserveDeploys(ev model.Event) {
	if ev.Type != model.EvTodoUpdated {
		return
	}
	t, ok := ev.Data.(model.Todo)
	if !ok || t.Status != model.StatusMerged || t.MergedCommit == "" {
		return
	}
	w := &s.merged
	w.mu.Lock()
	seen := w.merged[t.ID] || !w.primed
	if w.merged == nil {
		w.merged = map[string]bool{}
	}
	w.merged[t.ID] = true
	w.mu.Unlock()
	if seen {
		return
	}
	s.goDeploy(func() { s.deployMerge(t) })
}

// deployMerge queues the deploys merged task t triggers.
func (s *Server) deployMerge(t model.Todo) {
	p, err := s.deployProject(t.ProjectID)
	if err != nil || p.LinkedFromHub() {
		return
	}
	for _, e := range p.Environments {
		if e.DeploysOnMerge() {
			s.triggerDeploy(p, e, deployAsk{Trigger: model.DeployByMerge, Commit: t.MergedCommit, TriggerRef: t.ID}, Caller{Org: p.OrgID})
		}
	}
}

// deployRelease queues the deploys a release tag of p at sha, pushed for
// c, triggers, and returns them by environment (a blocked one recorded
// failed, with why). A pre-release tag skips the environments that don't
// include pre-releases.
func (s *Server) deployRelease(p model.Project, tag, sha string, c Caller) map[string]model.Deploy {
	out := map[string]model.Deploy{}
	if p.LinkedFromHub() || tag == "" || sha == "" {
		return out
	}
	f, _ := release.ParseFormat(p.TagFormat) // valid: the tag was made or matched in it
	pre := f.IsPre(tag)
	for _, e := range p.Environments {
		if e.DeploysRelease(pre) {
			if d, ok := s.triggerDeploy(p, e, deployAsk{Trigger: model.DeployByRelease, Commit: sha, TriggerRef: tag}, c); ok {
				out[e.Name] = d
			}
		}
	}
	return out
}

// promoteLive queues the deploys deploy d, just live, triggers: to each
// environment of its project that promotes from d's and deploys on its own.
// A rollback promotes nothing: it goes back, not on.
func (s *Server) promoteLive(d model.Deploy) {
	if d.Rollback || d.Status != model.DeployLive || d.Commit == "" {
		return
	}
	p, err := s.deployProject(d.ProjectID)
	if err != nil || p.LinkedFromHub() {
		return
	}
	for _, e := range p.Environments {
		if e.DeploysOnPromote(d.Environment) {
			s.triggerDeploy(p, e, deployAsk{Trigger: model.DeployByPromote, PromoteFrom: d.Environment, TriggerRef: d.ID}, Caller{Org: p.OrgID})
		}
	}
}

// triggerDeploy queues the deploy a asks for (a.Trigger: what started it,
// a.TriggerRef: the task merged, the tag, the deploy promoted; a.Commit or
// a.PromoteFrom: what it deploys) to e of p for c (Dash itself when c has
// no user). A merge's or a promotion's deploy still waiting to start
// (queued, or awaiting an approval nobody gave yet) is moved on to the
// newer commit instead of queueing another. One that a freeze or a
// requirement blocks is recorded failed, with the reason, so the Deploys
// page shows that it didn't go. A release tag's deploy is recorded waiting
// for the tag's release build (waitForBuild), and checked when the build
// ends: every release deploy waits for it. It returns the deploy it
// queued, moved on or recorded, if any.
func (s *Server) triggerDeploy(p model.Project, e model.Environment, a deployAsk, c Caller) (model.Deploy, bool) {
	c.Org = p.OrgID
	c.Agent = false
	a.Environment = e.Name
	trigger, commit, ref := a.Trigger, a.Commit, a.TriggerRef
	if trigger == model.DeployByMerge || trigger == model.DeployByPromote {
		var src model.Deploy
		if trigger == model.DeployByPromote {
			var ok bool
			if src, ok = s.Store.LiveDeploy(p.ID, a.PromoteFrom); !ok || src.Commit == "" {
				return model.Deploy{}, false
			}
			commit = src.Commit
		}
		for _, d := range s.Store.ListDeploys(p.ID, e.Name) {
			if d.Trigger != trigger || d.Status != model.DeployQueued && d.Status != model.DeployAwaiting || d.Approval != nil {
				continue
			}
			if moved, err := s.Store.UpdateDeploy(d.ID, func(x *model.Deploy) error {
				if x.Status != model.DeployQueued && x.Status != model.DeployAwaiting {
					return errUnchanged // it started meanwhile
				}
				x.Ref, x.TriggerRef = commit, ref
				if trigger == model.DeployByPromote {
					x.Artifact, x.PromotedFrom, x.Tag = src.Artifact, src.ID, src.Tag
				}
				return nil
			}); err == nil {
				slog.Info("deploy: trigger moved on", "project", p.Name, "environment", e.Name, "trigger", trigger, "id", d.ID, "commit", commit)
				return moved, true
			}
		}
	}
	if trigger == model.DeployByRelease {
		return s.waitForBuild(p, e, commit, ref, c)
	}
	d, err := s.as(c).requestDeploy(p, a)
	if err == nil {
		slog.Info("deploy: triggered", "project", p.Name, "environment", e.Name, "trigger", trigger, "ref", ref, "id", d.ID)
		return d, true
	}
	why, blocked := strings.CutPrefix(err.Error(), errConflict.Error()+": blocked: ")
	if !blocked {
		slog.Warn("deploy: trigger", "project", p.Name, "environment", e.Name, "trigger", trigger, "ref", ref, "err", err)
		return model.Deploy{}, false
	}
	// Recorded as the queue records a deploy blocked at its turn: failed,
	// with the reason (and so notified like one). Made awaiting, which the
	// queue never runs, then failed at once.
	d, err = s.Store.CreateDeploy(model.Deploy{ProjectID: p.ID, Environment: e.Name, Ref: commit, Trigger: trigger, TriggerRef: ref,
		Promote: a.PromoteFrom != "", PromotedEnv: a.PromoteFrom,
		By: c.User, ByName: s.username(c.User), Status: model.DeployAwaiting})
	if err != nil {
		return model.Deploy{}, false
	}
	if failed, err := s.Store.UpdateDeploy(d.ID, func(x *model.Deploy) error {
		x.Error = "blocked: " + why
		x.SetStatus(model.DeployFailed, time.Now())
		return nil
	}); err == nil {
		d = failed
	}
	slog.Info("deploy: triggered, blocked", "project", p.Name, "environment", e.Name, "trigger", trigger, "ref", ref, "why", why)
	return d, true
}
