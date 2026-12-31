package model

import (
	"strings"
	"time"
)

// Scan scopes: what part of the repository a scan looks at.
const (
	ScopeRepo          = "repo"            // the whole repository
	ScopeSinceLastScan = "since_last_scan" // what changed since the previous run of the same scan
	ScopeSinceMain     = "since_main"      // the checkout's branch compared with the default branch
	ScopePath          = "path"            // one directory or file
)

// Scan kinds. A kind sets the type of a finding that names none, and the
// issues a scan files carry it (Issue.ScanKind), so they can be filtered by it.
const (
	ScanKindSecurity        = "security"
	ScanKindCodeReview      = "code_review"
	ScanKindDependencies    = "dependencies"
	ScanKindTests           = "tests"
	ScanKindDocs            = "docs"
	ScanKindPerformance     = "performance"
	ScanKindDeadCode        = "dead_code"
	ScanKindFlakyTests      = "flaky_tests"
	ScanKindAccessibility   = "accessibility"
	ScanKindBreakingChanges = "breaking_changes"
	ScanKindMaintainability = "maintainability"
	ScanKindSupplyChain     = "supply_chain"
	// ScanKindDigest writes a digest of what changed (ScanRun.Digest) rather
	// than a list of problems; it files a finding only for a clear bug.
	ScanKindDigest = "digest"
	ScanKindCustom = "custom"
)

// ScanKinds are the scan kinds, custom last.
func ScanKinds() []string {
	return []string{
		ScanKindSecurity, ScanKindCodeReview, ScanKindDependencies, ScanKindTests, ScanKindDocs,
		ScanKindPerformance, ScanKindDeadCode, ScanKindFlakyTests, ScanKindAccessibility,
		ScanKindBreakingChanges, ScanKindMaintainability, ScanKindSupplyChain, ScanKindDigest, ScanKindCustom,
	}
}

// scanKindAliases are other names accepted for a kind (after lower-casing
// and turning '-' and ' ' into '_').
var scanKindAliases = map[string]string{
	"sec": ScanKindSecurity, "vuln": ScanKindSecurity, "vulns": ScanKindSecurity,
	"review":     ScanKindCodeReview,
	"dependency": ScanKindDependencies, "deps": ScanKindDependencies, "dep": ScanKindDependencies,
	"test": ScanKindTests, "testing": ScanKindTests, "coverage": ScanKindTests, "test_coverage": ScanKindTests,
	"doc": ScanKindDocs, "documentation": ScanKindDocs,
	"perf":     ScanKindPerformance,
	"deadcode": ScanKindDeadCode, "unused": ScanKindDeadCode, "unused_code": ScanKindDeadCode,
	"flaky": ScanKindFlakyTests, "flaky_test": ScanKindFlakyTests, "flakes": ScanKindFlakyTests, "flakiness": ScanKindFlakyTests,
	"a11y":     ScanKindAccessibility,
	"breaking": ScanKindBreakingChanges, "breaking_change": ScanKindBreakingChanges, "breaks": ScanKindBreakingChanges,
	"duplication": ScanKindMaintainability, "duplicate_code": ScanKindMaintainability, "duplicates": ScanKindMaintainability,
	"complexity": ScanKindMaintainability, "refactor": ScanKindMaintainability, "refactoring": ScanKindMaintainability,
	"supplychain": ScanKindSupplyChain, "ci": ScanKindSupplyChain, "ci_cd": ScanKindSupplyChain, "cicd": ScanKindSupplyChain,
	"architecture": ScanKindDigest, "architecture_digest": ScanKindDigest, "what_changed": ScanKindDigest, "changes": ScanKindDigest,
}

// NormalizeScanKind is a scan kind's canonical name: lower case, '-' and
// ' ' as '_', aliases resolved ("test" is tests, "perf" performance, "a11y"
// accessibility, "dead-code" dead_code). It does not check that the result
// is a kind.
func NormalizeScanKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	k = strings.NewReplacer("-", "_", " ", "_").Replace(k)
	if a, ok := scanKindAliases[k]; ok {
		return a
	}
	return k
}

// ScanRun statuses.
const (
	ScanRunning   = "running"
	ScanSucceeded = "succeeded"
	ScanFailed    = "failed"
	ScanSkipped   = "skipped"  // nothing changed since the last run
	ScanCanceled  = "canceled" // stopped by the user; never restarted
	// ScanInterrupted: Dash stopped (shut down or crashed) during the run.
	// It is started over once at the next startup; see ResumedAs.
	ScanInterrupted = "interrupted"
)

// What started a scan run (ScanRun.Trigger).
const (
	TriggerManual   = "manual"   // a person, with Run now
	TriggerSchedule = "schedule" // its cron schedule, at the cron time
	// TriggerEarly is a scheduled run started before its cron time, as the
	// 5-hour usage window was about to reset with usage to spare
	// (EarlyRun).
	TriggerEarly = "early"
	// TriggerResume is a run that starts over an interrupted one.
	TriggerResume = "resume"
)

// ScanRun is one run of a scan template on a project. A scan only reads the
// code; what it finds goes into the project's Issues, never onto a branch.
type ScanRun struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Scan      string `json:"scan"`    // template name; its issues have source "scan:<name>"
	Trigger   string `json:"trigger"` // TriggerManual, TriggerSchedule, TriggerEarly or TriggerResume
	// StartedBy is, on a hub, the user the run is for: who started it, or
	// for a scheduled run who last turned its schedule on or changed it
	// (ScanSetting.ScheduledBy). 0: no one's; it runs only on a runner
	// that takes other members' work.
	StartedBy int64 `json:"started_by,omitempty"`
	// ResumedFrom is the interrupted run this one starts over (trigger
	// "resume"); ResumedAs, on the interrupted run, the run that did.
	ResumedFrom string `json:"resumed_from,omitempty"`
	ResumedAs   string `json:"resumed_as,omitempty"`
	Scope       string `json:"scope"`
	Path        string `json:"path,omitempty"`  // for ScopePath
	Commit      string `json:"commit"`          // what was scanned
	Since       string `json:"since,omitempty"` // for incremental scopes: the commit diffed against
	// Incremental says the run looked only at Since..Commit; false for a
	// since_last_scan run without a previous run, which scans everything.
	Incremental bool   `json:"incremental,omitempty"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
	// Answer is the agent's final message, kept when no findings could be
	// read from it so they aren't lost and the failure can be looked into.
	Answer     string     `json:"answer,omitempty"`
	Note       string     `json:"note,omitempty"` // e.g. why it was skipped
	Activity   string     `json:"activity,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	CostUSD    float64    `json:"cost_usd,omitempty"`
	Turns      int        `json:"turns,omitempty"`
	// Findings is how many valid findings the run recorded; Invalid how many
	// the agent returned that were dropped (no title, unknown severity, …).
	Findings int `json:"findings"`
	Invalid  int `json:"invalid,omitempty"`
	// Ignored is how many valid findings were below MinSeverity, the scan's
	// minimum severity when the run's findings were recorded ("": none was
	// set). They are in no other count.
	Ignored     int          `json:"ignored,omitempty"`
	MinSeverity Severity     `json:"min_severity,omitempty"`
	Counts      UpsertCounts `json:"counts"`
	// NewTasks and ReopenedTasks are the ids of the draft tasks this run
	// added: for new issues, and for issues a merged task had fixed that
	// came back. For "show me what's new".
	NewTasks      []string `json:"new_tasks,omitempty"`
	ReopenedTasks []string `json:"reopened_tasks,omitempty"`
	// Critical and High count new and reopened issues of that severity;
	// Urgent is their sum (runs from before the split only have Urgent).
	Critical int `json:"critical,omitempty"`
	High     int `json:"high,omitempty"`
	Urgent   int `json:"urgent,omitempty"`
	// Digest is what a digest scan (ScanKindDigest) wrote about the changes
	// it looked at; nil for other scans.
	Digest *ScanDigest `json:"digest,omitempty"`
}

// ScanDigest is a digest scan's read of what changed on the default branch:
// the full text, and its few headline items for the summaries.
type ScanDigest struct {
	// Headline are its most notable items, one plain line each (at most
	// MaxDigestHeadline); none when nothing notable changed.
	Headline []string `json:"headline,omitempty"`
	// Text is the digest, in Markdown. Tasks are linked by their app path
	// (/p/<project>/tasks/<id>).
	Text string `json:"text"`
}

// MaxDigestHeadline is how many headline items a digest keeps.
const MaxDigestHeadline = 5

// ScanSetting is what a user changed about a scan in the UI: its schedule,
// the findings it reports, and what they approved of a repository template. A repository template is
// code anyone with merge rights can change, so its extra tools and its
// schedule only take effect once a user approves them in Dash.
type ScanSetting struct {
	ProjectID string `json:"project_id"`
	Scan      string `json:"scan"`
	// Enabled overrides whether the schedule runs; nil = the default.
	Enabled *bool `json:"enabled,omitempty"`
	// Schedule overrides the template's cron expression; "" = the template's.
	Schedule string `json:"schedule,omitempty"`
	// ApprovedSchedule is the repository template's cron expression the
	// user approved; it keeps running even if the template's changes.
	ApprovedSchedule string `json:"approved_schedule,omitempty"`
	// ApprovedTools is the exact tool list of the repository template the
	// user approved; once the template asks for other tools, it no longer
	// applies and the scan runs with read-only tools.
	ApprovedTools []string `json:"approved_tools,omitempty"`
	// Early lets the scheduled scan run before its cron time when the
	// Claude usage has room to spare (nil: off).
	Early *EarlyRun `json:"early,omitempty"`
	// MinSeverity is the least severe finding the scan reports: those below
	// it are ignored (ScanRun.Ignored). "" reports all.
	MinSeverity Severity `json:"min_severity,omitempty"`
	// ScheduledBy is who last turned the schedule on or changed it: its
	// scheduled runs are theirs (ScanRun.StartedBy).
	ScheduledBy int64 `json:"scheduled_by,omitempty"`
	// UpdatedAt is when the setting last changed; the schedule counts from
	// it, so a change of MinSeverity alone leaves it.
	UpdatedAt time.Time `json:"updated_at"`
}

// EarlyRun values for When.
const (
	EarlyAnyTime = "any"   // whenever the 5-hour window resets
	EarlyNight   = "night" // only when it resets at night
)

// EarlyRun is a scheduled scan's "Run early if there's spare usage": it
// still runs once per cron period, but early, shortly before the 5-hour
// usage window resets, while that window has usage to spare. The scan
// package has the defaults (scan.EarlyLead, scan.EarlyCeiling).
type EarlyRun struct {
	On   bool   `json:"on"`
	When string `json:"when,omitempty"` // EarlyAnyTime ("") or EarlyNight
	// LeadMinutes overrides how long before the reset the scan may start
	// (0: the default).
	LeadMinutes int `json:"lead_minutes,omitempty"`
	// MaxPercent overrides the 5-hour window's utilization the scan starts
	// below (0: the default).
	MaxPercent int `json:"max_percent,omitempty"`
}

// ScanTemplate is a custom scan a user wrote in Dash, kept per project next
// to the repository's .dash/scans templates. Unlike those, it is trusted like
// a built-in: its tools and schedule need no separate approval, since only a
// Dash user can change it. The scan package validates it (scan.Custom).
type ScanTemplate struct {
	ProjectID string    `json:"project_id"`
	Name      string    `json:"name"`
	Title     string    `json:"title,omitempty"`
	Kind      string    `json:"kind"`
	Scope     string    `json:"scope"`
	Path      string    `json:"path,omitempty"`
	Model     string    `json:"model,omitempty"`
	Effort    string    `json:"effort,omitempty"`
	Schedule  string    `json:"schedule,omitempty"`
	Tools     []string  `json:"tools,omitempty"`
	Prompt    string    `json:"prompt"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
