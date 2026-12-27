package cli

import (
	"fmt"

	"github.com/EMOBase/emobase-cli/internal/checks"
	"github.com/spf13/cobra"
)

func (a *App) doctorCmd() *cobra.Command {
	var fix, withLive, strict bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the cross-repository configuration and optionally fix it",
		Long: `doctor compares every stack's .env with the authoritative emobase-infra
values, checks uniqueness of ports, URLs and databases, and validates Keycloak
realm/issuer references. It reports the setup (production = main, development = dev) and warns when
stacks disagree or an EMOBase image does not match the setup.

  --fix        apply safe fixes (fill missing values, normalise URLs)
  --fix --yes  also apply choose-class fixes (copy emobase-infra's value)
  --live       also inspect running containers, MySQL, Keycloak and HTTP
  --strict     exit non-zero on warnings as well as errors

Destructive changes (a Keycloak issuer or realm origin after the first import)
are never applied automatically.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, err := a.Workspace()
			if err != nil {
				return err
			}
			rep := runChecks(ws, withLive, cmd)
			addStateFindings(ws, rep)
			out := cmd.OutOrStdout()

			var applied []checks.Change
			if fix {
				applied, err = checks.Apply(ws, rep, a.Yes)
				if err != nil {
					return err
				}
				if len(applied) > 0 {
					if reloaded, rerr := a.Workspace(); rerr == nil {
						ws = reloaded
						rep = runChecks(ws, withLive, cmd)
						addStateFindings(ws, rep)
					}
				}
			}

			_, warns, _ := rep.Counts()
			failed := rep.HasErrors() || (strict && warns > 0)
			if a.JSON {
				if err := a.writeJSON(out, ws, rep, applied); err != nil {
					return err
				}
				if failed {
					return ErrFindings
				}
				return nil
			}

			fmt.Fprint(out, renderDoctor(rep, applied, fix, a.Yes, withLive, setupLabelForWorkspace(ws)))
			if failed {
				return ErrFindings
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "apply safe fixes to .env files (.env.bak is kept)")
	cmd.Flags().BoolVar(&withLive, "live", false, "also inspect running containers, MySQL, Keycloak and HTTP endpoints")
	cmd.Flags().BoolVar(&strict, "strict", false, "exit non-zero on warnings as well as errors")
	return cmd
}

func hasChoose(rep *checks.Report) bool {
	for _, f := range rep.Findings {
		if f.Fix == checks.FixChoose && f.Severity == checks.Error {
			return true
		}
	}
	return false
}
