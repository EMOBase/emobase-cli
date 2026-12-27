package cli

import (
	"fmt"
	"strings"

	"github.com/EMOBase/emobase-cli/internal/scaffold"
	"github.com/EMOBase/emobase-cli/internal/workspace"
	"github.com/spf13/cobra"
)

func (a *App) switchCmd() *cobra.Command {
	var noGit, dryRun bool
	cmd := &cobra.Command{
		Use:   "switch <main|dev>",
		Short: "Switch every stack between production (main) and development (dev) setups",
		Long: `switch selects the production (main) or development (dev) setup for every stack.
It checks out each repository's branch for that setup and aligns rolling EMOBase
images in each stack's .env. Repositories without a dev branch (infra,
portal-deploy) stay on main in development; images without a dev build
(portal-web, annotation) also stay on :main.

Pinned release images and third-party images are left alone. It does not pull
images or restart stacks; apply the switch with emobase update --no-git.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			channel := strings.ToLower(strings.TrimSpace(args[0]))
			if !validChannel(channel) {
				return fmt.Errorf("unknown setup %q (use main for production or dev for development)", args[0])
			}
			ws, err := a.Workspace()
			if err != nil {
				return err
			}
			selected := ws.All()
			if len(selected) == 0 {
				return fmt.Errorf("no stacks found to switch")
			}
			out := cmd.OutOrStdout()
			r := &scaffold.Runner{DryRun: dryRun, Stdout: out, Stderr: cmd.ErrOrStderr()}

			for _, st := range selected {
				if st.Role != workspace.RoleInfra && st.MissingEnv {
					return fmt.Errorf("%s has no .env; run emobase create or ./init.sh first", st.Dir)
				}
			}
			if !noGit {
				for _, st := range selected {
					if !gitIsRepo(st.Dir) {
						continue
					}
					dirty, err := gitTrackedDirty(st.Dir)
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
						notes = append(notes, fmt.Sprintf("%s is not a git checkout; branch unchanged", st.Name))
						continue
					}
					target := expectedBranch(st, channel)
					local := gitLocalBranchExists(st.Dir, target)
					remote := gitRemoteBranchExists(st.Dir, target)
					if !local && !remote {
						return fmt.Errorf("%s has no %s branch; fetch it or create it before switching (or use --no-git)", st.Name, target)
					}
					if current := gitBranch(st.Dir); current != target {
						var err error
						if local {
							err = r.Exec(st.Dir, "git", "checkout", target)
						} else {
							err = r.Exec(st.Dir, "git", "checkout", "-b", target, "--track", "origin/"+target)
						}
						if err != nil {
							return fmt.Errorf("checkout %s in %s failed: %w (untracked files conflicting with the target branch must be moved out of the checkout)", target, st.Name, err)
						}
					}
					if remote {
						if err := r.Exec(st.Dir, "git", "merge", "--ff-only", "origin/"+target); err != nil {
							return fmt.Errorf("update %s in %s failed: %w (untracked files conflicting with the target branch must be moved out of the checkout)", target, st.Name, err)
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
			}

			fmt.Fprint(out, renderImageChangesWithHint(imageTarget{Name: ""}, changes,
				"Apply the switch with: emobase update --no-git"))
			if dryRun {
				fmt.Fprintf(out, "Dry run: setup change to %s was not applied.\n", setupKind(channel))
			} else {
				if noGit {
					notes = append(notes, "--no-git left checkout branches unchanged")
				}
				if resolved, ok := resolveChannel(ws); ok {
					synced, drifted := 0, 0
					for _, d := range channelDrifts(ws) {
						if d.Status == "drift" {
							drifted++
						} else {
							synced++
						}
					}
					fmt.Fprintf(out, "Setup: %s is active (%d image(s) synced, %d drifted).\n",
						setupLabel(resolved), synced, drifted)
				} else {
					fmt.Fprintf(out, "Setup: %s\n", setupLabel(""))
					fmt.Fprintln(out, "  "+channelInconsistencyMessage(ws))
				}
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
	cmd.Flags().BoolVar(&noGit, "no-git", false, "do not checkout or pull git branches")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print planned git and image changes without applying them")
	return cmd
}
