package policy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Harness environment variables that carry deployment policy. They are set on
// the Harness (spec.env), not the AgentTemplate, so a prompt edit can never
// turn on act mode: the harness turns them into both Hermes approvals.deny
// rules (deterministic) and a generated SOUL.md section (advisory).
const (
	EnvActionMode       = "CAUSELY_ACTION_MODE"        // observe (default) | act
	EnvGitHubRepo       = "CAUSELY_GITHUB_REPO"        // owner/name the agent may read and fix
	EnvScopeNamespaces  = "CAUSELY_SCOPE_NAMESPACES"   // comma-separated; empty = no restriction
	EnvMaxTurnDuration  = "CAUSELY_MAX_TURN_DURATION"  // Go duration; 0 disables; default 20m
	EnvMaxSweepDuration = "CAUSELY_MAX_SWEEP_DURATION" // Go duration for a sweep turn; 0 disables; default 60m
	EnvMaxPerSweep      = "CAUSELY_MAX_INVESTIGATIONS_PER_SWEEP"
	EnvLedger           = "CAUSELY_LEDGER"       // github-issue (default) | off
	EnvDedupWindow      = "CAUSELY_DEDUP_WINDOW" // Go duration; default 24h
	EnvGitHubToken      = "GH_TOKEN"             // read by gh and git (via gh credential helper)
	ActionModeObserve   = "observe"
	ActionModeAct       = "act"
	LedgerGitHubIssue   = "github-issue"
	LedgerOff           = "off"
	// LedgerLabel marks the GitHub issues that record investigations.
	LedgerLabel = "causely-investigation"
)

// removedEnv are former policy and credential variables for cluster access,
// which the investigator no longer has.
var removedEnv = []string{"CAUSELY_ALLOW_KUBE_MUTATIONS", "CAUSELY_KUBE_API_SERVER", "KUBECONFIG_DATA"}

// RemovedEnv lists them, for the harness to keep them out of the agent's
// environment too.
func RemovedEnv() []string { return append([]string(nil), removedEnv...) }

type Policy struct {
	ActionMode      string
	GitHubRepo      string
	ScopeNamespaces []string
	// MaxTurnDuration cancels a Hermes turn that runs longer than this.
	MaxTurnDuration time.Duration
	// MaxSweepDuration replaces MaxTurnDuration for a sweep turn (a prompt
	// that starts with SweepMarker), which investigates several issues.
	MaxSweepDuration time.Duration
	// MaxPerSweep caps how many issues one sweep investigates.
	MaxPerSweep int
	// Ledger is ledgerGitHubIssue or ledgerOff. The ledger is a GitHub issue
	// per Causely issue in GitHubRepo, labeled ledgerLabel; it is how
	// ephemeral Actors know an issue was already investigated.
	Ledger      string
	DedupWindow time.Duration
}

const (
	DefaultMaxTurnDuration  = 20 * time.Minute
	DefaultMaxSweepDuration = 60 * time.Minute
	DefaultMaxPerSweep      = 3
	MaxPerSweepLimit        = 20
	DefaultDedupWindow      = 24 * time.Hour
)

// SweepMarker starts the prompt of a scheduled sweep (see
// deploy/kagent/scheduled-sweep.json). The system prompt keys sweep mode off
// it, and the runner uses it to apply MaxSweepDuration instead of
// MaxTurnDuration.
const SweepMarker = "[causely-sweep]"

func IsSweepPrompt(prompt string) bool {
	return strings.HasPrefix(strings.TrimSpace(prompt), SweepMarker)
}

// TurnLimit is the wall-clock limit for one turn with this prompt.
func (p Policy) TurnLimit(prompt string) time.Duration {
	if IsSweepPrompt(prompt) {
		return p.MaxSweepDuration
	}
	return p.MaxTurnDuration
}

// LedgerEnabled reports whether the agent can actually use the ledger: it
// needs a repository, and the caller must also have a GitHub token.
func (p Policy) LedgerEnabled() bool { return p.Ledger == LedgerGitHubIssue && p.GitHubRepo != "" }

func parseDuration(getenv func(string) string, name string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%s must be a non-negative duration like 20m, got %q", name, raw)
	}
	return d, nil
}

func (p Policy) Acting() bool { return p.ActionMode == ActionModeAct }

var (
	repoPattern      = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	namespacePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

func Load(getenv func(string) string) (Policy, error) {
	p := Policy{ActionMode: strings.ToLower(strings.TrimSpace(getenv(EnvActionMode)))}
	switch p.ActionMode {
	case "":
		p.ActionMode = ActionModeObserve
	case ActionModeObserve, ActionModeAct:
	default:
		return Policy{}, fmt.Errorf("%s must be %q or %q, got %q", EnvActionMode, ActionModeObserve, ActionModeAct, p.ActionMode)
	}
	// The investigator has no cluster access: no kubectl, no kubeconfig. A
	// stale Harness env that still configures it fails loudly instead of
	// being ignored.
	for _, name := range removedEnv {
		if strings.TrimSpace(getenv(name)) != "" {
			return Policy{}, fmt.Errorf("%s is no longer supported: the investigator has no cluster access (see README, \"Safety model\")", name)
		}
	}
	p.GitHubRepo = strings.TrimSpace(getenv(EnvGitHubRepo))
	if p.GitHubRepo != "" && !repoPattern.MatchString(p.GitHubRepo) {
		return Policy{}, fmt.Errorf("%s must look like owner/name, got %q", EnvGitHubRepo, p.GitHubRepo)
	}
	for _, ns := range strings.Split(getenv(EnvScopeNamespaces), ",") {
		ns = strings.TrimSpace(ns)
		if ns == "" {
			continue
		}
		if !namespacePattern.MatchString(ns) {
			return Policy{}, fmt.Errorf("%s contains invalid namespace %q", EnvScopeNamespaces, ns)
		}
		p.ScopeNamespaces = append(p.ScopeNamespaces, ns)
	}
	var err error
	if p.MaxTurnDuration, err = parseDuration(getenv, EnvMaxTurnDuration, DefaultMaxTurnDuration); err != nil {
		return Policy{}, err
	}
	if p.MaxSweepDuration, err = parseDuration(getenv, EnvMaxSweepDuration, DefaultMaxSweepDuration); err != nil {
		return Policy{}, err
	}
	if p.DedupWindow, err = parseDuration(getenv, EnvDedupWindow, DefaultDedupWindow); err != nil {
		return Policy{}, err
	}
	p.MaxPerSweep = DefaultMaxPerSweep
	if raw := strings.TrimSpace(getenv(EnvMaxPerSweep)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > MaxPerSweepLimit {
			return Policy{}, fmt.Errorf("%s must be an integer from 1 to %d, got %q", EnvMaxPerSweep, MaxPerSweepLimit, raw)
		}
		p.MaxPerSweep = n
	}
	p.Ledger = strings.ToLower(strings.TrimSpace(getenv(EnvLedger)))
	switch p.Ledger {
	case "":
		p.Ledger = LedgerGitHubIssue
	case LedgerGitHubIssue, LedgerOff:
	default:
		return Policy{}, fmt.Errorf("%s must be %q or %q, got %q", EnvLedger, LedgerGitHubIssue, LedgerOff, p.Ledger)
	}
	return p, nil
}

// DenyPatterns returns Hermes approvals.deny globs. Hermes matches them
// case-insensitively with fnmatch against normalized/deobfuscated variants of
// every terminal command, before any approval-bypass mode. They are defense
// in depth: Hermes' execute_code tool can spawn processes without going
// through terminal(), so the real boundary is what the credentials allow
// (scopes on GH_TOKEN and on the Causely token). See README "Safety model".
func DenyPatterns(p Policy) []string {
	deny := []string{
		// Never print credentials. The adapter keeps them out of the terminal
		// environment (see acpharness.PrepareProcessEnvironment); these block the obvious
		// ways to go looking for them anyway.
		"*gh_token*",
		"*anthropic_api_key*",
		"*openai_api_key*",
		"*kagent_credential*",
		"*causely-secrets*",
		"*/proc/*/environ*",
		"*gh* auth token*",
		"*git-credential*",
		"*credential fill*",
		"*--show-token*",
		"*/var/run/secrets/*",
		// GitHub actions that are never the agent's call, even in act mode.
		"*git* push*--force*",
		"*git* push* -f*",
		"*git* push*:main*",
		"*git* push* main",
		"*git* push* main *",
		"*git* push*:master*",
		"*git* push* master",
		"*git* push* master *",
		"*gh* pr merge*",
		"*gh* pr review*",
		"*gh* repo delete*",
		"*gh* repo edit*",
		"*gh* secret*",
		"*gh* variable*",
		"*gh* workflow run*",
	}
	// The ledger only ever creates issues and comments on them.
	deny = append(deny,
		"*gh* issue delete*",
		"*gh* issue transfer*",
		"*gh* issue lock*",
		"*gh* label delete*",
	)
	if !p.Acting() {
		// Observe mode: report only. No branch pushes, no PRs, no write
		// calls through the raw API. The one write allowed is the ledger
		// (creating and commenting on causely-investigation issues), and
		// only when it is enabled; the GitHub token then needs Issues write
		// but still no Contents or Pull requests write.
		deny = append(deny,
			"*git* push*",
			"*gh* pr create*",
			"*gh* pr edit*",
			"*gh* pr comment*",
			"*gh* pr close*",
			"*gh* pr ready*",
			"*gh* issue edit*",
			"*gh* issue close*",
			"*gh* release*",
			"*gh* repo create*",
			"*gh* repo fork*",
			"*gh* api* -x*",
			"*gh* api*--method*",
			"*gh* api* -f*",
			"*gh* api*--field*",
			"*gh* api*--raw-field*",
			"*gh* api*--input*",
		)
		if !p.LedgerEnabled() {
			deny = append(deny,
				"*gh* issue create*",
				"*gh* issue comment*",
				"*gh* label create*",
			)
		}
	}
	return deny
}
