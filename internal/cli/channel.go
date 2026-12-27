package cli

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/EMOBase/emobase-cli/internal/checks"
	"github.com/EMOBase/emobase-cli/internal/live"
	"github.com/EMOBase/emobase-cli/internal/ui"
	"github.com/EMOBase/emobase-cli/internal/workspace"
)

const (
	channelMain = "main"
	channelDev  = "dev"
)

func validChannel(channel string) bool {
	return channel == channelMain || channel == channelDev
}

func setupKind(channel string) string {
	switch channel {
	case channelMain:
		return "production"
	case channelDev:
		return "development"
	default:
		return "mixed"
	}
}

func setupLabel(channel string) string {
	switch channel {
	case channelMain:
		return "production (main)"
	case channelDev:
		return "development (dev)"
	default:
		return "mixed (stacks are on different branches)"
	}
}

func setupLabelForWorkspace(ws *workspace.Workspace) string {
	channel, ok := resolveChannel(ws)
	if !ok {
		return setupLabel("")
	}
	return setupLabel(channel)
}

func renderSetupHeader(ws *workspace.Workspace) string {
	return "Setup: " + setupLabelForWorkspace(ws) + "\n"
}

type branchRule struct {
	Role workspace.Role
	Main string
	Dev  string
}

// channelBranches lists the checkout branch each stack role uses per channel.
// Repositories without a dev branch stay on main on the dev channel.
var channelBranches = []branchRule{
	{Role: workspace.RoleInfra, Main: "main", Dev: "main"},
	{Role: workspace.RolePortal, Main: "main", Dev: "main"},
	{Role: workspace.RoleSpecies, Main: "main", Dev: "dev"},
}

func expectedBranch(st *workspace.Stack, channel string) string {
	for _, r := range channelBranches {
		if r.Role != st.Role {
			continue
		}
		if channel == channelDev {
			return r.Dev
		}
		return r.Main
	}
	return channelMain
}

func gitBranch(dir string) string {
	out, err := exec.Command("git", "-C", dir, "symbolic-ref", "--short", "-q", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitIsRepo(dir string) bool {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func gitLocalBranchExists(dir, branch string) bool {
	return exec.Command("git", "-C", dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func gitRemoteBranchExists(dir, branch string) bool {
	return exec.Command("git", "-C", dir, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch).Run() == nil
}

func gitBranchExists(dir, branch string) bool {
	return gitLocalBranchExists(dir, branch) || gitRemoteBranchExists(dir, branch)
}

func gitHasRemotes(dir string) bool {
	out, err := exec.Command("git", "-C", dir, "remote").Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// gitTrackedDirty reports tracked modifications only; untracked files such as
// backups are left in place and never block a channel switch.
func gitTrackedDirty(dir string) (bool, error) {
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain", "--untracked-files=no").Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}

func branchLabel(branch string) string {
	if branch == "" {
		return "(detached HEAD)"
	}
	return branch
}

func channelConsistent(ws *workspace.Workspace, channel string) (bool, []string) {
	var wrong []string
	for _, st := range ws.All() {
		if !gitIsRepo(st.Dir) {
			continue
		}
		want := expectedBranch(st, channel)
		have := gitBranch(st.Dir)
		if have != want {
			wrong = append(wrong, fmt.Sprintf("%s is on %s (expected %s)", st.Name, branchLabel(have), want))
		}
	}
	return len(wrong) == 0, wrong
}

// resolveChannel returns the channel all stacks currently agree on. When both
// channels match (for example a portal-only workspace without species), main
// is used.
func resolveChannel(ws *workspace.Workspace) (string, bool) {
	mainOK, _ := channelConsistent(ws, channelMain)
	devOK, _ := channelConsistent(ws, channelDev)
	switch {
	case mainOK:
		return channelMain, true
	case devOK:
		return channelDev, true
	default:
		return "", false
	}
}

func channelInconsistencyMessage(ws *workspace.Workspace) string {
	var parts []string
	for _, st := range ws.All() {
		if !gitIsRepo(st.Dir) {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s on %s", st.Name, branchLabel(gitBranch(st.Dir))))
	}
	if len(parts) == 0 {
		return "stacks do not match a single setup"
	}
	return "stacks are not on a consistent setup: " + strings.Join(parts, ", ")
}

// imageTag returns the tag of an image reference, or "" when it has none or
// is pinned by digest only.
func imageTag(ref string) string {
	name := strings.TrimSpace(ref)
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	colon := strings.LastIndex(name, ":")
	if colon < 0 || colon < strings.LastIndex(name, "/") {
		return ""
	}
	return name[colon+1:]
}

func imageRepository(ref string) string {
	name := strings.TrimSpace(ref)
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	colon := strings.LastIndex(name, ":")
	if colon >= 0 && colon > strings.LastIndex(name, "/") {
		name = name[:colon]
	}
	return name
}

func channelImage(t imageTarget, channel string) string {
	if channel == channelDev && t.DevImage != "" {
		return t.DevImage
	}
	return t.Repository + ":" + channelMain
}

func targetAppliesToStack(st *workspace.Stack, t imageTarget) bool {
	if st.Role != t.Role {
		return false
	}
	if t.ComposeFile != "" && !stackUsesComposeFile(st, t.ComposeFile) {
		return false
	}
	return true
}

func imageSyncStatus(t imageTarget, st *workspace.Stack, row imageRow, channel string) string {
	switch t.Policy {
	case imagePolicyPinned:
		return "pinned"
	case imagePolicyExempt:
		return "exempt"
	}
	if channel == "" {
		return ""
	}
	if stackUsesComposeFile(st, "compose.local.yml") && imageTag(row.Image) == "local" {
		return "local"
	}
	if row.Image == channelImage(t, channel) {
		return "ok"
	}
	return "drift"
}

type channelDrift struct {
	Stack    *workspace.Stack
	Channel  string
	Target   string
	Variable string
	Expected string
	Actual   string
	Source   string
	Status   string
}

func channelDrifts(ws *workspace.Workspace) []channelDrift {
	channel, ok := resolveChannel(ws)
	if !ok {
		return nil
	}
	var drifts []channelDrift
	for _, t := range managedImages {
		if t.Policy != imagePolicyChannel {
			continue
		}
		for _, st := range imageStacks(ws, t) {
			if st.MissingEnv {
				continue
			}
			row := imageRowFor(t, st)
			if row.Image == "" && row.Default == "" {
				continue
			}
			drifts = append(drifts, channelDrift{
				Stack: st, Channel: channel, Target: t.Name, Variable: t.Variable,
				Expected: channelImage(t, channel), Actual: row.Image, Source: row.Source,
				Status: imageSyncStatus(t, st, row, channel),
			})
		}
	}
	return drifts
}

func channelActual(d channelDrift) string {
	if d.Actual == "" {
		return "(unset)"
	}
	return d.Actual
}

// addChannelFindings reports stack channel inconsistency first; image drift is
// only checked once every stack agrees on one channel.
func addChannelFindings(ws *workspace.Workspace, rep *checks.Report) {
	if _, ok := resolveChannel(ws); !ok {
		rep.Add(checks.Advisory("channel.stacks", "workspace", checks.Warn,
			channelInconsistencyMessage(ws),
			"run `emobase switch main` (production) or `emobase switch dev` (development)"))
		return
	}
	for _, d := range channelDrifts(ws) {
		if d.Status != "drift" {
			continue
		}
		scope := checks.ScopeOf(d.Stack)
		stack, variable := d.Stack, d.Variable
		expected, old, target := d.Expected, d.Actual, d.Target
		rep.Add(checks.Action("channel.image", scope, checks.Warn, checks.FixSafe,
			fmt.Sprintf("%s image %s does not match the %s setup (expected %s)", target, channelActual(d), setupKind(d.Channel), expected),
			fmt.Sprintf("run `emobase doctor --fix` or `emobase image reset %s`", target),
			func() ([]checks.Change, error) {
				if stack.MissingEnv {
					return nil, fmt.Errorf("%s has no .env", stack.Dir)
				}
				if !stack.Env.Set(variable, expected) {
					return nil, nil
				}
				if err := stack.Env.Save(); err != nil {
					return nil, fmt.Errorf("save %s: %w", stack.EnvPath, err)
				}
				return []checks.Change{{Scope: scope, Key: variable, Old: old, New: expected}}, nil
			}))
	}
}

func liveExpectedTarget(st *workspace.Stack, service string) (imageTarget, bool) {
	for _, t := range managedImages {
		if t.Policy != imagePolicyChannel || !targetAppliesToStack(st, t) {
			continue
		}
		for _, name := range t.Services {
			if name == service {
				return t, true
			}
		}
	}
	return imageTarget{}, false
}

// liveChannelFindings compares running containers with the resolved channel
// images using their Compose service. A :local image is ignored when the stack
// explicitly includes compose.local.yml.
func liveChannelFindings(st *workspace.Stack, channel string, containers []live.Container) []checks.Finding {
	var findings []checks.Finding
	seen := map[string]bool{}
	for _, c := range containers {
		if c.Image == "" {
			continue
		}
		target, ok := liveExpectedTarget(st, c.Service)
		if !ok {
			continue
		}
		if stackUsesComposeFile(st, "compose.local.yml") && imageTag(c.Image) == "local" {
			continue
		}
		expected := channelImage(target, channel)
		if c.Image == expected || seen[c.Image] {
			continue
		}
		seen[c.Image] = true
		findings = append(findings, checks.Advisory("channel.live", checks.ScopeOf(st), checks.Warn,
			fmt.Sprintf("%s container %s runs %s but the %s setup expects %s", st.Name, c.Service, c.Image, setupKind(channel), expected),
			fmt.Sprintf("run `emobase update --no-git --only %s` or `emobase up --pull --only %s`", st.Name, st.Name)))
	}
	return findings
}

// addLiveChannelChecks compares running container images with the resolved
// channel images. It does nothing while the stacks disagree on a channel.
func addLiveChannelChecks(ctx context.Context, ws *workspace.Workspace, rep *checks.Report) {
	if !live.DockerAvailable(ctx) {
		return
	}
	channel, ok := resolveChannel(ws)
	if !ok {
		return
	}
	for _, st := range ws.All() {
		if st.Role == workspace.RoleInfra || st.MissingEnv {
			continue
		}
		containers, err := live.ComposePS(ctx, st.Dir)
		if err != nil {
			continue
		}
		for _, f := range liveChannelFindings(st, channel, containers) {
			rep.Add(f)
		}
	}
}

// channelWarnings returns human-readable consistency or image drift lines.
func channelWarnings(ws *workspace.Workspace, stacks []*workspace.Stack) []string {
	channel, ok := resolveChannel(ws)
	if !ok {
		return []string{channelInconsistencyMessage(ws) + "; run `emobase switch main` (production) or `emobase switch dev` (development)"}
	}
	selected := map[*workspace.Stack]bool{}
	for _, st := range stacks {
		selected[st] = true
	}
	var warnings []string
	for _, d := range channelDrifts(ws) {
		if !selected[d.Stack] || d.Status != "drift" {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("%s: %s image %s does not match the %s setup (expected %s)",
			d.Stack.Name, d.Target, channelActual(d), setupKind(channel), d.Expected))
	}
	return warnings
}

func renderChannelWarnings(warnings []string) string {
	if len(warnings) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintln(&b, title("Setup warnings"))
	for _, w := range warnings {
		fmt.Fprintf(&b, "  %s %s\n", ui.Severity(checks.Warn), w)
	}
	fmt.Fprintln(&b)
	return b.String()
}
