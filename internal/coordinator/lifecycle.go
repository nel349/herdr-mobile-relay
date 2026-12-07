package coordinator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/agentmail"
	"github.com/0cv/herdr-mobile-relay/internal/backend"
	"github.com/0cv/herdr-mobile-relay/internal/herdr"
	"github.com/0cv/herdr-mobile-relay/internal/herdrstart"
	"github.com/0cv/herdr-mobile-relay/internal/hermesprofiles"
	"github.com/0cv/herdr-mobile-relay/internal/profiles"
	"github.com/0cv/herdr-mobile-relay/internal/question"
)

const (
	// agentStartProcessTimeoutMS caps the --timeout handed to a single
	// `herdr agent start`. The effective value is the caller's remaining
	// budget, so a retry can never ask Herdr to outlive the request.
	agentStartProcessTimeoutMS = 30000
	// agentStartResponseReserve keeps the startup work ahead of the command
	// deadline, so a failure is classified precisely instead of surfacing as a
	// context timeout the phone cannot act on.
	agentStartResponseReserve = 5 * time.Second
	customAgentPollInterval   = 250 * time.Millisecond
	// agentStartRetryInitial and agentStartRetryMax bound the wait between
	// start attempts while Herdr refuses the freshly created pane: its shell
	// has not reached a prompt yet. Herdr answers agent_pane_busy in about a
	// millisecond, before its own --timeout applies, and every attempt forks a
	// subprocess through an 8-slot semaphore shared with every other pane
	// command. The interval therefore grows instead of polling flat out.
	agentStartRetryInitial = 50 * time.Millisecond
	agentStartRetryMax     = 1500 * time.Millisecond
)

var (
	agentNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	modelIDPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
	sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

type StartRequest struct {
	ProfileID   string
	WorkspaceID string
	TabID       string
	Name        string
	Cwd         string
	Prompt      string
	// Model is an optional CLI model identifier passed via `--model <model>` when supported.
	Model string
	// ForkFromSessionID is an optional Claude Code session ID to fork natively via
	// `--resume <id> --fork-session`, leaving the source session untouched.
	ForkFromSessionID string
	// ApprovalMode selects how the launched agent handles command permissions:
	// "" / "default" (ask as usual), "auto" (CLI smart auto-approve), or "bypass" (skip all prompts).
	ApprovalMode string
	// HermesProfile is the Hermes Agent profile (`hermes -p <name>`) the launch
	// should select. It is empty for every other agent kind, and for a Hermes
	// launch that did not pick one at all; both start the default profile.
	HermesProfile string
}

type StartResult struct {
	PromptNotReady bool           `json:"-"`
	Identity       LaunchIdentity `json:"-"`
	PaneID         string         `json:"pane_id"`
	Name           string         `json:"name"`
	Cwd            string         `json:"cwd"`
	WorkspaceID    string         `json:"workspace_id,omitempty"`
}

type Lifecycle struct {
	state        *State
	herdr        backend.Backend
	profiles     *profiles.Resolver
	home         string
	waitForRetry func(context.Context, time.Duration) bool
	// starter starts Herdr when a session is started while it isn't
	// running; nil where the relay does not start it.
	starter *herdrstart.Starter
}

func NewLifecycle(client backend.Backend, resolver *profiles.Resolver) *Lifecycle {
	home, _ := os.UserHomeDir()
	return &Lifecycle{herdr: client, profiles: resolver, home: home}
}

func (l *Lifecycle) ValidateStart(request StartRequest) (profiles.Profile, StartRequest, error) {
	profile, ok := l.profiles.Profile(request.ProfileID)
	if !ok {
		return profiles.Profile{}, request, errors.New("profile_id is not available")
	}
	// A Hermes profile is a property of the Hermes launcher, not of the pane:
	// `hermes -p x` is the only thing the relay can do with it, so any other
	// kind that carried the field would have its value silently ignored.
	// Rejecting here keeps the phone honest instead of starting a different
	// agent than the form showed.
	if request.HermesProfile != "" {
		if profile.Kind != "hermes" {
			return profiles.Profile{}, request, errors.New("hermes_profile is only valid for Hermes agents")
		}
		if !hermesprofiles.Valid(request.HermesProfile) {
			return profiles.Profile{}, request, fmt.Errorf("hermes_profile must match %s", hermesprofiles.NamePattern)
		}
		// Existence is checked before any pane is created: `hermes` would
		// otherwise fail inside the new terminal, leaving the user a dead
		// pane to clean up and no obvious cause.
		if !hermesprofiles.Exists(l.home, request.HermesProfile) {
			return profiles.Profile{}, request, fmt.Errorf("hermes profile %q is not installed on this computer", request.HermesProfile)
		}
	}
	request.Model = strings.TrimSpace(request.Model)
	if request.Model != "" {
		if !supportsModelFlag(profile.Kind) {
			return profiles.Profile{}, request, fmt.Errorf("model selection at launch is not supported for %s", profile.Kind)
		}
		if !modelIDPattern.MatchString(request.Model) {
			return profiles.Profile{}, request, errors.New("model identifier contains invalid characters")
		}
	}
	request.ForkFromSessionID = strings.TrimSpace(request.ForkFromSessionID)
	if request.ForkFromSessionID != "" {
		if !supportsNativeFork(profile.Kind) {
			return profiles.Profile{}, request, errors.New("fork_from_session_id is only supported for Claude agents")
		}
		if !sessionIDPattern.MatchString(request.ForkFromSessionID) {
			return profiles.Profile{}, request, errors.New("fork_from_session_id contains invalid characters")
		}
	}
	request.ApprovalMode = strings.TrimSpace(strings.ToLower(request.ApprovalMode))
	if request.ApprovalMode != "" && request.ApprovalMode != "default" {
		if _, err := approvalModeArgs(profile.Kind, request.ApprovalMode); err != nil {
			return profiles.Profile{}, request, err
		}
	}
	if !agentNamePattern.MatchString(request.Name) {
		return profiles.Profile{}, request, errors.New("name must match [a-z][a-z0-9_-]{0,31}")
	}
	if len([]rune(request.Prompt)) > promptMaxChars {
		return profiles.Profile{}, request, errors.New("prompt exceeds maximum length")
	}
	cwd, err := l.ResolveCwd(request.Cwd)
	if err != nil {
		return profiles.Profile{}, request, err
	}
	request.Cwd = cwd
	return profile, request, nil
}

func (l *Lifecycle) Start(ctx context.Context, profile profiles.Profile, request StartRequest) (result StartResult, resultErr error) {
	expectedTerminal := ""
	if l.state != nil {
		snapshot := l.state.beginLaunch()
		defer func() {
			if resultErr == nil && result.PaneID != "" {
				result.Identity = l.state.finishLaunch(snapshot, result.PaneID)
				if expectedTerminal != "" {
					if result.Identity.TerminalID != "" && result.Identity.TerminalID != expectedTerminal {
						result.Identity.Valid = false
					}
					result.Identity.TerminalID = expectedTerminal
				}
			}
		}()
	}
	if existing := l.reconcileExisting(ctx, profile.ID, request); existing.PaneID != "" {
		expectedTerminal = existing.TerminalID
		return StartResult{PaneID: existing.PaneID, Name: request.Name, Cwd: request.Cwd, WorkspaceID: request.WorkspaceID, PromptNotReady: l.herdr.CapabilityStatus().OneStepLaunch && request.Prompt != ""}, nil
	}

	if l.nameInUse(ctx, request.Name) {
		return StartResult{}, &NameInUseError{Name: request.Name}
	}

	deadline, ok := ctx.Deadline()
	if !ok {
		return StartResult{}, errors.New("agent start requires an absolute deadline")
	}
	startupDeadline := deadline.Add(-agentStartResponseReserve)
	if !time.Now().Before(startupDeadline) {
		return StartResult{}, herdr.ErrNotStarted
	}
	startupCtx, cancel := context.WithDeadline(ctx, startupDeadline)
	defer cancel()

	if l.starter != nil {
		if _, err := l.starter.EnsureRunning(startupCtx); err != nil {
			return StartResult{}, errors.Join(herdr.ErrNotStarted, err)
		}
	}
	inventory, err := l.herdr.GetInventory(startupCtx)
	if err != nil {
		return StartResult{}, err
	}
	workspaces, err := l.herdr.WorkspaceList(startupCtx)
	if err != nil {
		return StartResult{}, err
	}
	workspaceID := request.WorkspaceID
	if workspaceID != "" && !workspaceExists(workspaces, workspaceID) {
		return StartResult{}, errors.New("workspace is unavailable")
	}
	if workspaceID == "" {
		workspaceID = SelectWorkspaceForCwd(request.Cwd, inventory.Panes, workspaces, l.home)
	}

	if l.herdr.CapabilityStatus().OneStepLaunch {
		args, err := l.launchArgs(profile.Kind, request)
		if err != nil {
			return result, err
		}
		argv := append(append([]string(nil), profile.Argv...), args...)
		if profile.Kind == "codex" && len(argv) > 0 {
			argv = append([]string{argv[0], "--no-daemon"}, argv[1:]...)
		}
		pane, ready, err := l.herdr.LaunchTerminal(startupCtx, argv, request.Cwd, request.Name, workspaceID, request.TabID, request.Prompt != "")
		if err != nil {
			return result, err
		}
		expectedTerminal = pane.TerminalID
		result = StartResult{PaneID: pane.ID, Name: request.Name, Cwd: request.Cwd, WorkspaceID: pane.WorkspaceID, PromptNotReady: request.Prompt != "" && !ready}
		ownership := profiles.PaneIdentity{PaneID: pane.ID, TerminalID: pane.TerminalID, TabID: pane.TabID, WorkspaceID: pane.WorkspaceID}
		if err := l.profiles.RememberVerified(ownership, profile.ID); err != nil {
			return result, partiallyApplied("agent started but profile ownership could not be saved", err)
		}
		return result, nil
	}

	target, err := l.createTarget(startupCtx, workspaceID, request.Name, request.Cwd)
	if err != nil {
		return StartResult{}, err
	}

	result = StartResult{PaneID: target.PaneID, Name: request.Name, Cwd: request.Cwd, WorkspaceID: target.WorkspaceID}
	panes, err := l.herdr.PaneList(startupCtx)
	if err != nil {
		return result, fmt.Errorf("verify new terminal: %w", err)
	}
	var ownership profiles.PaneIdentity
	for _, pane := range panes {
		if pane.ID == target.PaneID {
			ownership = profiles.PaneIdentity{PaneID: pane.ID, TerminalID: pane.TerminalID, TabID: pane.TabID, WorkspaceID: pane.WorkspaceID}
			break
		}
	}
	expectedTerminal = ownership.TerminalID
	if ownership.TerminalID == "" {
		return result, errors.New("cannot verify the new terminal; agent was not started")
	}
	if err := l.profiles.BeginLaunchOwnership(ownership, profile.ID); err != nil {
		return result, err
	}
	startErr := l.startInTarget(startupCtx, profile, request, target.PaneID)
	if startErr != nil {
		// The target stays open. Herdr created it, so closing it would destroy
		// the workspace the user asked for and leave nothing to retry into. An
		// uncertain dispatch may also have left an agent running in it, and
		// the phone is told to review that agent before retrying.
		return result, startErr
	}

	if err := l.profiles.RememberVerified(ownership, profile.ID); err != nil {
		return result, partiallyApplied("agent started but profile ownership could not be saved", err)
	}
	return result, nil
}

func (l *Lifecycle) createTarget(ctx context.Context, workspaceID, label, cwd string) (*herdr.CreateResult, error) {
	if workspaceID != "" {
		return l.herdr.TabCreate(ctx, workspaceID, cwd, label, newSessionShellEnv...)
	}
	workspaceLabel := filepath.Base(cwd)
	if workspaceLabel == "." || workspaceLabel == string(filepath.Separator) || workspaceLabel == "" {
		workspaceLabel = "workspace"
	}
	result, err := l.herdr.WorkspaceCreate(ctx, cwd, workspaceLabel, newSessionShellEnv...)
	if err != nil {
		return nil, err
	}
	if result.TabID == "" {
		return result, nil
	}
	if err := l.herdr.TabRename(ctx, result.TabID, label); err != nil {
		_ = l.herdr.StopPane(ctx, result.PaneID)
		return nil, fmt.Errorf("label new tab: %w", err)
	}
	return result, nil
}

func (l *Lifecycle) startInTarget(ctx context.Context, profile profiles.Profile, request StartRequest, paneID string) error {
	name := request.Name
	// Herdr types the agent's command into the new shell. If the shell is
	// waiting on a question of its own, that question would take the first
	// letter and the rest would run as a different command, so nothing is
	// typed and the phone is told what the shell asks.
	if question := l.shellQuestion(ctx, paneID); question != "" {
		return &ShellAskingError{Question: question}
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(herdr.ErrNotStarted, err)
	}
	if profile.Kind != "" {
		agentArgs, err := l.launchArgs(profile.Kind, request)
		if err != nil {
			return err
		}
		return l.startKindAgent(ctx, profile.Kind, name, paneID, agentArgs)
	}
	if len(profile.Argv) == 0 {
		return errors.New("profile has no executable argv")
	}
	if err := l.herdr.PaneRun(ctx, paneID, profile.Argv); err != nil {
		return err
	}
	ticker := time.NewTicker(customAgentPollInterval)
	defer ticker.Stop()
	for {
		info, err := l.herdr.AgentGet(ctx, paneID)
		if err == nil && (info.Running || info.Status != "") {
			if err := l.herdr.RenameAgent(ctx, paneID, name); err != nil {
				return partiallyApplied("custom agent was already started", err)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			// PaneRun completed successfully, so the profile command was
			// dispatched even though its eventual agent state is unknown.
			return fmt.Errorf("%w: wait for custom agent: %v", herdr.ErrDispatchedUnknown, ctx.Err())
		case <-ticker.C:
		}
	}
}

// startKindAgent retries while Herdr refuses the target pane. A pane created
// milliseconds earlier is still running shell startup, and Herdr rejects the
// start with agent_pane_busy before its own --timeout window opens, so the
// timeout the relay passes cannot cover it. The refusal proves nothing ran,
// which makes the retry safe.
func (l *Lifecycle) startKindAgent(ctx context.Context, kind, name, paneID string, agentArgs []string) error {
	wait := l.waitForRetry
	if wait == nil {
		wait = waitForAgentRetry
	}
	err := retryAgentStart(ctx, func() error {
		_, err := l.herdr.StartAgent(ctx, name, kind, paneID, remainingTimeoutMS(ctx), agentArgs...)
		return err
	}, wait)
	// Herdr waits for the agent to be ready, and calls one stopped on its folder-trust question
	// "blocked during startup". It did start: it waits for the person to trust the folder, which
	// the phone asks as a card, and its first message is kept until then.
	var cliErr *herdr.CLIError
	if err != nil && errors.As(err, &cliErr) && cliErr != nil && cliErr.Code == "agent_not_ready" && l.trustQuestionShown(paneID, kind) {
		return nil
	}
	return err
}

// trustQuestionShown reads a pane once and answers whether its agent asks to trust the folder.
func (l *Lifecycle) trustQuestionShown(paneID, agent string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	read, err := l.herdr.ReadPane(ctx, paneID, 80, "ansi")
	return err == nil && question.TrustQuestionOpen(string(read.Content), agent)
}

// launchArgs is the agent-side argv for an agent started from the phone, the
// same on both launch paths (Herdr's one-step launch and the older path).
func (l *Lifecycle) launchArgs(kind string, request StartRequest) ([]string, error) {
	args, err := kindAgentArgs(kind, request.HermesProfile, agentmail.FolderForAgents())
	if err != nil {
		return nil, err
	}
	extra, err := branchLaunchArgs(kind, request.Model, request.ForkFromSessionID, request.ApprovalMode)
	if err != nil {
		return nil, err
	}
	return append(args, extra...), nil
}

func supportsModelFlag(kind string) bool {
	switch kind {
	case "claude", "agy", "antigravity-cli", "codex", "gemini":
		return true
	default:
		return false
	}
}

func supportsNativeFork(kind string) bool {
	return kind == "claude"
}

func approvalModeArgs(kind, mode string) ([]string, error) {
	switch mode {
	case "", "default":
		return nil, nil
	case "auto":
		switch kind {
		case "claude":
			return []string{"--permission-mode", "auto"}, nil
		case "agy", "antigravity-cli":
			return []string{"--mode", "auto"}, nil
		case "codex":
			return []string{"--approve-for-me"}, nil
		default:
			return nil, fmt.Errorf("approval_mode %q is not supported for %s", mode, kind)
		}
	case "bypass":
		switch kind {
		case "claude", "agy", "antigravity-cli":
			return []string{"--dangerously-skip-permissions"}, nil
		case "codex":
			return []string{"--dangerously-bypass-approvals-and-sandbox"}, nil
		default:
			return nil, fmt.Errorf("approval_mode %q is not supported for %s", mode, kind)
		}
	default:
		return nil, fmt.Errorf("approval_mode %q must be default, auto, or bypass", mode)
	}
}

func branchLaunchArgs(kind, model, forkFromSessionID, approvalMode string) ([]string, error) {
	var args []string
	if forkFromSessionID != "" {
		if !supportsNativeFork(kind) {
			return nil, errors.New("fork_from_session_id is only supported for Claude agents")
		}
		if !sessionIDPattern.MatchString(forkFromSessionID) {
			return nil, errors.New("fork_from_session_id contains invalid characters")
		}
		args = append(args, "--resume", forkFromSessionID, "--fork-session")
	}
	if model != "" {
		if !supportsModelFlag(kind) {
			return nil, fmt.Errorf("model selection at launch is not supported for %s", kind)
		}
		if !modelIDPattern.MatchString(model) {
			return nil, errors.New("model identifier contains invalid characters")
		}
		args = append(args, "--model", model)
	}
	approvalArgs, err := approvalModeArgs(kind, approvalMode)
	if err != nil {
		return nil, err
	}
	args = append(args, approvalArgs...)
	return args, nil
}

// kindAgentArgs is the agent-side argv for a supported kind: Hermes' profile,
// and for Antigravity CLI the agent-mail folder, when there is one, added to
// its workspace so reading mail never has to leave its sandbox.
func kindAgentArgs(kind, hermesProfile, mailFolder string) ([]string, error) {
	args, err := hermesProfileArgs(hermesProfile)
	if err != nil {
		return nil, err
	}
	if isAntigravityKind(kind) && mailFolder != "" {
		args = append(args, "--add-dir", mailFolder)
	}
	return args, nil
}

// isAntigravityKind answers whether a profile's kind starts Antigravity CLI:
// Herdr's own kind is agy, and the profile found through Herdr's integration is
// antigravity-cli.
func isAntigravityKind(kind string) bool {
	return kind == "agy" || kind == "antigravity-cli"
}

// hermesProfileArgs is the agent-side argv that selects a Hermes profile.
// `-p default` is passed when the phone names default explicitly: hermes
// resolves it to the root home, and sending the choice unchanged keeps the
// start command identical to what the user picked. An empty value means the
// launch never chose, so no -p is sent and hermes applies its own default.
//
// The name is re-checked here even though ValidateStart already did: this is
// the last frame before it becomes argv, and a name that cannot be a profile
// must never reach the command line. A name that fails the check is an error
// rather than a silent nil: dropping -p would start Hermes on whatever profile
// is sticky on the host, which is a different agent than the user asked for.
func hermesProfileArgs(name string) ([]string, error) {
	if name == "" {
		return nil, nil
	}
	if !hermesprofiles.Valid(name) {
		return nil, fmt.Errorf("hermes_profile %q must match %s", name, hermesprofiles.NamePattern)
	}
	return []string{"-p", name}, nil
}

func retryAgentStart(ctx context.Context, start func() error, wait func(context.Context, time.Duration) bool) error {
	delay := agentStartRetryInitial
	for {
		err := start()
		if err == nil || !herdr.IsTransientRefused(err) {
			return err
		}
		if !wait(ctx, delay) {
			return err
		}
		delay = min(delay*2, agentStartRetryMax)
	}
}

func waitForAgentRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// remainingTimeoutMS is the budget the caller still holds. Handing Herdr a
// fixed timeout would let one attempt outlive the request, so a retry could
// never run; it would also outlive the phone's own deadline.
func remainingTimeoutMS(ctx context.Context) int {
	deadline, ok := ctx.Deadline()
	if !ok {
		return agentStartProcessTimeoutMS
	}
	remaining := time.Until(deadline).Milliseconds()
	if remaining <= 0 {
		return 0
	}
	return int(min(remaining, agentStartProcessTimeoutMS))
}

// NameInUseError refuses a start under a name another session already uses.
type NameInUseError struct{ Name string }

func (e *NameInUseError) Error() string {
	return fmt.Sprintf("a session named %q is already running; pick another name", e.Name)
}

// nameInUse answers whether another session already runs under this name. Herdr keeps names
// unique: a second agent started under a taken one runs, but Herdr does not register it, so the
// phone would never see it while the start said it worked. The same name in the same folder is
// the phone asking again for a start it already made, which reconcileExisting answers first.
// When Herdr cannot be asked, the start goes on, as before.
func (l *Lifecycle) nameInUse(ctx context.Context, name string) bool {
	inventory, err := l.herdr.GetInventory(ctx)
	if err != nil || inventory == nil {
		return false
	}
	for _, pane := range inventory.Panes {
		if pane.Name == name {
			return true
		}
	}
	return false
}

func (l *Lifecycle) reconcileExisting(ctx context.Context, profileID string, request StartRequest) profiles.PaneIdentity {
	inventory, err := l.herdr.GetInventory(ctx)
	if err != nil {
		return profiles.PaneIdentity{}
	}
	for _, pane := range inventory.Panes {
		if pane.Name != request.Name {
			continue
		}
		cwd, err := filepath.EvalSymlinks(pane.Cwd)
		if err != nil || cwd != request.Cwd {
			continue
		}
		if request.WorkspaceID != "" && pane.WorkspaceID != request.WorkspaceID {
			continue
		}
		target := profiles.PaneIdentity{PaneID: pane.ID, TerminalID: pane.TerminalID, TabID: pane.TabID, WorkspaceID: pane.WorkspaceID}
		if l.profiles.OwnsTarget(target, profileID) {
			return target
		}
	}
	return profiles.PaneIdentity{}
}

func workspaceExists(workspaces []herdr.Workspace, workspaceID string) bool {
	for _, workspace := range workspaces {
		if workspace.ID == workspaceID {
			return true
		}
	}
	return false
}

func (l *Lifecycle) ResolveCwd(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("cwd is required")
	}
	home, err := filepath.Abs(l.home)
	if err != nil {
		return "", errors.New("home directory is unavailable")
	}
	absolute, err := filepath.Abs(raw)
	if err != nil {
		return "", errors.New("cwd is invalid")
	}
	resolvedHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", errors.New("home directory is unavailable")
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", errors.New("cwd is not an accessible directory inside the home directory")
	}
	relative, err := filepath.Rel(resolvedHome, resolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("cwd must be inside the home directory")
	}
	if relative == "." {
		return "", errors.New("cwd must be a project directory below the home directory")
	}
	root, err := os.OpenRoot(resolvedHome)
	if err != nil {
		return "", errors.New("home directory is unavailable")
	}
	defer root.Close()
	directory, err := root.Open(relative)
	if err != nil {
		return "", errors.New("cwd is not an accessible directory inside the home directory")
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || !info.IsDir() {
		return "", errors.New("cwd is not an accessible directory")
	}
	return resolved, nil
}

// SelectWorkspaceForCwd freezes the label/exclusive/majority heuristic used by
// the Python reference. Ambiguous candidates deliberately return no match.
func SelectWorkspaceForCwd(cwd string, panes []herdr.Pane, workspaces []herdr.Workspace, home string) string {
	target, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return ""
	}
	type counts struct{ matching, total int }
	byWorkspace := make(map[string]counts)
	for _, pane := range panes {
		if pane.WorkspaceID == "" {
			continue
		}
		count := byWorkspace[pane.WorkspaceID]
		count.total++
		paneCwd, err := filepath.EvalSymlinks(pane.Cwd)
		if err == nil && paneCwd == target {
			count.matching++
		}
		byWorkspace[pane.WorkspaceID] = count
	}
	candidates := make(map[string]bool)
	for workspaceID, count := range byWorkspace {
		if count.matching > 0 {
			candidates[workspaceID] = true
		}
	}
	if len(candidates) == 0 {
		return ""
	}

	labels := map[string]bool{filepath.Base(target): true}
	if resolvedHome, err := filepath.EvalSymlinks(home); err == nil && target == resolvedHome {
		labels["~"] = true
	}
	var labelled []string
	for _, workspace := range workspaces {
		if candidates[workspace.ID] && labels[workspace.Label] {
			labelled = append(labelled, workspace.ID)
		}
	}
	if len(labelled) == 1 {
		return labelled[0]
	}

	var exclusive []string
	for workspaceID := range candidates {
		count := byWorkspace[workspaceID]
		if count.matching == count.total {
			exclusive = append(exclusive, workspaceID)
		}
	}
	if len(exclusive) == 1 {
		return exclusive[0]
	}

	var majority []string
	for workspaceID := range candidates {
		count := byWorkspace[workspaceID]
		if count.matching*2 > count.total {
			majority = append(majority, workspaceID)
		}
	}
	if len(majority) == 1 {
		return majority[0]
	}
	return ""
}
