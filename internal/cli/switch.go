package cli

import (
	"fmt"
	"strings"

	"github.com/EMOBase/emobase-cli/internal/scaffold"
	"github.com/EMOBase/emobase-cli/internal/workspace"
	"github.com/spf13/cobra"
)

func (a *App) switchCmd() *cobra.Command {
	var only string
	var noGit, dryRun bool
	cmd := &cobra.Command{
		Use:   "switch <main|dev>",
		Short: "Switch stacks to a deployment channel and align EMOBase images",
		Long: `switch checks out the channel branch where the repository has it, records the
channel in the workspace ledger, and aligns rolling EMOBase images in each
stack's .env to the channel image list. Images whose repository has no dev build
(for example portal-web and annotation) stay on :main on the dev channel.

Repositories without the requested branch (for example emobase-portal-deploy
has no dev branch) keep their current branch. Pinned release images and
third-party images are left alone. It does not pull images or restart stacks;
run emobase update --no-git --pull or emobase up --pull afterwards.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			channel := strings.ToLower(strings.TrimSpace(args[0]))
			if !validChannel(channel) {
				return fmt.Errorf("unknown channel %q (use main or dev)", args[0])
			}
			ws, err := a.Workspace()
			if err != nil {
				return err
			}
			workspaceWide := strings.TrimSpace(only) == ""
			stacks, err := selectStacks(ws, only)
			if err != nil {
				return err
			}
			var selected []*workspace.Stack
			for _, st := range stacks {
				if st.Role != workspace.RoleInfra {
					selected = append(selected, st)
				}
			}
			if len(selected) == 0 {
				return fmt.Errorf("no portal or species stacks selected to switch")
			}

			out := cmd.OutOrStdout()
			r := &scaffold.Runner{DryRun: dryRun, Stdout: out, Stderr: cmd.ErrOrStderr()}

			for _, st := range selected {
				if st.MissingEnv {
					return fmt.Errorf("%s has no .env; run emobase create or ./init.sh first", st.Dir)
				}
			}
			if !noGit {
				for _, st := range selected {
					if !gitIsRepo(st.Dir) {
						continue
					}
					dirty, err := gitWorktreeDirty(st.Dir)
					if err != nil {
						return fmt.Errorf("git status %s: %w", st.Dir, err)
					}
					if dirty {
						return fmt.Errorf("%s has uncommitted changes; commit or stash them before switching (or use --no-git)", st.Dir)
					}
					if !dryRun && gitHasRemotes(st.Dir) {
						if err := r.Exec(st.Dir, "git", "fetch", "--quiet", "--prune"); err != nil {
							return fmt.Errorf("fetch %s: %w (use --no-git to skip git)", st.Name, err)
						}
					}
				}
			}

			var changes []imageChange
			type envWrite struct {
				stack *workspace.Stack
				key   string
				value string
			}
			var writes []envWrite
			for _, st := range selected {
				for _, t := range managedImages {
					if t.Policy != imagePolicyChannel || !targetAppliesToStack(st, t) {
						continue
					}
					row := imageRowFor(t, st)
					if row.Image == "" && row.Default == "" {
						continue
					}
					desired := channelImage(t, channel)
					if row.Image == desired {
						continue
					}
					old, _ := st.Get(t.Variable)
					changes = append(changes, imageChange{
						Target: t.Name, Checkout: st.Name, Variable: t.Variable,
						Old: old, New: desired, Default: composeImageDefault(st, t),
					})
					writes = append(writes, envWrite{stack: st, key: t.Variable, value: desired})
				}
			}

			var notes []string
			if !noGit {
				for _, st := range selected {
					if !gitIsRepo(st.Dir) {
						continue
					}
					local := gitLocalBranchExists(st.Dir, channel)
					remote := gitRemoteBranchExists(st.Dir, channel)
					if !local && !remote {
						current := gitBranch(st.Dir)
						if current == "" {
							current = "detached HEAD"
						}
						notes = append(notes, fmt.Sprintf("%s has no %s branch; checkout stays on %s", st.Name, channel, current))
						continue
					}
					if current := gitBranch(st.Dir); current != channel {
						if local {
							if err := r.Exec(st.Dir, "git", "checkout", channel); err != nil {
								return err
							}
						} else {
							if err := r.Exec(st.Dir, "git", "checkout", "-b", channel, "--track", "origin/"+channel); err != nil {
								return err
							}
						}
					}
					if remote {
						if err := r.Exec(st.Dir, "git", "merge", "--ff-only", "origin/"+channel); err != nil {
							return err
						}
					}
				}
			}

			if !dryRun {
				dirtyStacks := map[*workspace.Stack]bool{}
				for _, w := range writes {
					if w.stack.Env.Set(w.key, w.value) {
						dirtyStacks[w.stack] = true
					}
				}
				for st := range dirtyStacks {
					if err := st.Env.Save(); err != nil {
						return fmt.Errorf("save %s: %w", st.EnvPath, err)
					}
				}
				assignments := make(map[*workspace.Stack]string, len(selected))
				for _, st := range selected {
					assignments[st] = channel
				}
				wsChannel := ""
				if workspaceWide {
					wsChannel = channel
				}
				if err := setStackChannels(ws, assignments, wsChannel); err != nil {
					return fmt.Errorf("save workspace state: %w", err)
				}
			}

			fmt.Fprint(out, renderImageChanges(imageTarget{Name: ""}, changes))
			if dryRun {
				fmt.Fprintf(out, "Dry run: channel %s was not recorded.\n", channel)
			} else {
				synced, drifted := 0, 0
				want := map[*workspace.Stack]bool{}
				for _, st := range selected {
					want[st] = true
				}
				for _, d := range channelDrifts(ws) {
					if !want[d.Stack] {
						continue
					}
					if d.Status == "drift" {
						drifted++
					} else {
						synced++
					}
				}
				fmt.Fprintf(out, "Channel %s is recorded for %s (%d image(s) synced, %d drifted).\n",
					channel, stackNames(selected), synced, drifted)
			}
			if len(notes) > 0 {
				fmt.Fprintln(out)
				fmt.Fprintln(out, muted("Notes:"))
				for _, n := range notes {
					fmt.Fprintf(out, "  %s\n", n)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&only, "only", "", "limit to one stack (infra, portal, species, or a species/checkout name)")
	cmd.Flags().BoolVar(&noGit, "no-git", false, "do not checkout or pull git branches")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print planned git and image changes without applying them")
	return cmd
}

func stackNames(stacks []*workspace.Stack) string {
	names := make([]string, len(stacks))
	for i, st := range stacks {
		names[i] = st.Name
	}
	return strings.Join(names, ", ")
}
