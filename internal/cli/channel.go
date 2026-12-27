package cli

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/EMOBase/emobase-cli/internal/checks"
	"github.com/EMOBase/emobase-cli/internal/live"
	"github.com/EMOBase/emobase-cli/internal/state"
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

func gitWorktreeDirty(dir string) (bool, error) {
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) != "", nil
}

func workspaceChannel(ledger *state.File) string {
	if ledger != nil && validChannel(ledger.Channel) {
		return ledger.Channel
	}
	return channelMain
}

func stackChannels(ws *workspace.Workspace) map[*workspace.Stack]string {
	ledger, err := state.Load(ws.Root)
	if err != nil {
		ledger = nil
	}
	fallback := workspaceChannel(ledger)
	channels := make(map[*workspace.Stack]string)
	for _, st := range ws.All() {
		channel := fallback
		if ledger != nil {
			if entry := ledger.Stacks[stackKey(st)]; entry != nil && validChannel(entry.Channel) {
				channel = entry.Channel
			}
		}
		channels[st] = channel
	}
	return channels
}

func channelForStack(ws *workspace.Workspace, st *workspace.Stack) string {
	if ws != nil {
		if ledger, err := state.Load(ws.Root); err == nil {
			if entry := ledger.Stacks[stackKey(st)]; entry != nil && validChannel(entry.Channel) {
				return entry.Channel
			}
			return workspaceChannel(ledger)
		}
	}
	return channelMain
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
	channels := stackChannels(ws)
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
			channel := channels[st]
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

// addChannelFindings appends warnings for channel image and checkout drift.
func addChannelFindings(ws *workspace.Workspace, rep *checks.Report) {
	channels := stackChannels(ws)
	for _, d := range channelDrifts(ws) {
		if d.Status != "drift" {
			continue
		}
		rep.Add(checks.Advisory("channel.image", checks.ScopeOf(d.Stack), checks.Warn,
			fmt.Sprintf("%s image %s does not match channel %s (expected %s)", d.Target, channelActual(d), d.Channel, d.Expected),
			fmt.Sprintf("run `emobase switch %s` or `emobase image reset %s`", d.Channel, d.Target)))
	}
	for _, st := range ws.All() {
		if st.Role == workspace.RoleInfra {
			continue
		}
		channel := channels[st]
		branch := gitBranch(st.Dir)
		if branch == "" || branch == channel {
			continue
		}
		if !gitBranchExists(st.Dir, channel) {
			continue
		}
		rep.Add(checks.Advisory("channel.branch", checks.ScopeOf(st), checks.Warn,
			fmt.Sprintf("checkout is on branch %s but channel is %s", branch, channel),
			fmt.Sprintf("run `emobase switch %s`", channel)))
	}
}

// addLiveChannelChecks compares running container images with the stack channel.
func addLiveChannelChecks(ctx context.Context, ws *workspace.Workspace, rep *checks.Report) {
	if !live.DockerAvailable(ctx) {
		return
	}
	repos := map[string]bool{}
	for _, t := range managedImages {
		if t.Policy == imagePolicyChannel {
			repos[t.Repository] = true
		}
	}
	channels := stackChannels(ws)
	for _, st := range ws.All() {
		if st.Role == workspace.RoleInfra || st.MissingEnv {
			continue
		}
		channel := channels[st]
		containers, err := live.ComposePS(ctx, st.Dir)
		if err != nil {
			continue
		}
		seen := map[string]bool{}
		for _, c := range containers {
			if c.Image == "" || !repos[imageRepository(c.Image)] {
				continue
			}
			if imageTag(c.Image) == channel || seen[c.Image] {
				continue
			}
			seen[c.Image] = true
			rep.Add(checks.Advisory("channel.live", checks.ScopeOf(st), checks.Warn,
				fmt.Sprintf("%s container %s runs %s but channel %s expects :%s", st.Name, c.Service, c.Image, channel, channel),
				fmt.Sprintf("run `emobase up --only %s` after switching the images", st.Name)))
		}
	}
}

// channelWarnings returns human-readable drift lines for the selected stacks.
func channelWarnings(ws *workspace.Workspace, stacks []*workspace.Stack) []string {
	selected := map[*workspace.Stack]bool{}
	for _, st := range stacks {
		selected[st] = true
	}
	var warnings []string
	for _, d := range channelDrifts(ws) {
		if !selected[d.Stack] || d.Status != "drift" {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("%s: %s image %s does not match channel %s (expected %s)",
			d.Stack.Name, d.Target, channelActual(d), d.Channel, d.Expected))
	}
	channels := stackChannels(ws)
	for _, st := range stacks {
		if !selected[st] || st.Role == workspace.RoleInfra {
			continue
		}
		channel := channels[st]
		branch := gitBranch(st.Dir)
		if branch == "" || branch == channel || !gitBranchExists(st.Dir, channel) {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("%s: checkout is on branch %s but channel is %s", st.Name, branch, channel))
	}
	return warnings
}

func renderChannelWarnings(warnings []string) string {
	if len(warnings) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintln(&b, title("Channel warnings"))
	for _, w := range warnings {
		fmt.Fprintf(&b, "  %s %s\n", ui.Severity(checks.Warn), w)
	}
	fmt.Fprintln(&b)
	return b.String()
}

// setStackChannels records a workspace-wide channel when workspaceChannel is
// set, clearing per-stack overrides for the selected stacks. With an empty
// workspaceChannel each stack keeps its explicit override.
func setStackChannels(ws *workspace.Workspace, assignments map[*workspace.Stack]string, workspaceChannel string) error {
	ledger, err := state.Load(ws.Root)
	if err != nil {
		return err
	}
	if workspaceChannel != "" {
		ledger.Channel = workspaceChannel
	}
	for st, channel := range assignments {
		entry := ledger.Entry(stackKey(st))
		syncStackLedger(ws.Root, ws, st, entry)
		if workspaceChannel != "" {
			entry.Channel = ""
		} else {
			entry.Channel = channel
		}
	}
	return ledger.Save(ws.Root)
}
