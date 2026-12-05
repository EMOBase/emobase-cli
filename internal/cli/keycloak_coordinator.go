package cli

import (
	"fmt"
	"strings"

	"github.com/EMOBase/emobase-cli/internal/keycloak"
	"github.com/spf13/cobra"
)

type coordinatorOpts struct {
	species, realm, email, password string
	resetPassword, dryRun           bool
}

func (a *App) keycloakAddCoordinatorCmd() *cobra.Command {
	o := &coordinatorOpts{}
	cmd := &cobra.Command{
		Use:   "add-coordinator <species>",
		Short: "Create a community coordinator in the species and portal realms",
		Long: `Create a community coordinator account in a species realm and in the portal
realm. The email is used as the Keycloak username in both realms, and both
accounts start with the same temporary password.

The portal account needs the email because emobase-genomics records the token's
email claim as the uploader in its audit fields. Keycloak asks the coordinator
to choose a new password at first sign-in in each realm, so the initial value is
only for delivering the accounts. New users receive the realm default role,
which is what the genomics upload API requires.

Existing accounts are never reset implicitly. Pass --reset-password (or
--password) to update them and set the same temporary password in both realms.

This command runs on the portal host because the portal owns Keycloak. The
species realm defaults to emobase-<species>; use --realm for a custom or shared
realm. The portal realm is read from portal/.env. If both realms are the same,
one account is created.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.species = args[0]
			return a.runAddCoordinator(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.realm, "realm", "", "species realm (default: emobase-<species>)")
	f.StringVar(&o.email, "email", "", "email; used as the Keycloak username in both realms")
	f.StringVar(&o.password, "password", "", "initial temporary password (prompted or generated when omitted)")
	f.BoolVar(&o.resetPassword, "reset-password", false, "reset existing accounts to a new shared temporary password")
	f.BoolVar(&o.dryRun, "dry-run", false, "print what would change without changing Keycloak")
	return cmd
}

func (a *App) runAddCoordinator(cmd *cobra.Command, o *coordinatorOpts) error {
	ws, err := a.Workspace()
	if err != nil {
		return err
	}
	if ws.Portal == nil || ws.Portal.MissingEnv {
		return fmt.Errorf("no portal checkout found; add the coordinator on the portal host")
	}
	ctx := cmd.Context()
	if !o.dryRun && !keycloakRunning(ctx, ws) {
		return portalNotRunningError(cmd, ws)
	}
	publicURL, _ := ws.Portal.Get("KEYCLOAK_PUBLIC_URL")
	if strings.TrimSpace(publicURL) == "" {
		return fmt.Errorf("%s has no KEYCLOAK_PUBLIC_URL", ws.Portal.EnvPath)
	}
	admin, _ := ws.Portal.Get("KEYCLOAK_ADMIN")
	adminPass, _ := ws.Portal.Get("KEYCLOAK_ADMIN_PASSWORD")
	if strings.TrimSpace(admin) == "" || adminPass == "" {
		return fmt.Errorf("%s has no KEYCLOAK_ADMIN / KEYCLOAK_ADMIN_PASSWORD", ws.Portal.EnvPath)
	}

	speciesRealm, err := resolveSpeciesRealm(o.species, o.realm)
	if err != nil {
		return err
	}
	portalRealm, _ := ws.Portal.Get("KEYCLOAK_REALM")
	portalRealm = strings.TrimSpace(portalRealm)
	if portalRealm == "" {
		return fmt.Errorf("%s has no KEYCLOAK_REALM", ws.Portal.EnvPath)
	}
	if !validKeycloakName(portalRealm) {
		return fmt.Errorf("invalid portal realm %q", portalRealm)
	}

	if o.email == "" {
		if a.Yes {
			return fmt.Errorf("--email is required with --yes")
		}
		value, err := promptRequired(cmd, "Email", "jdoe@example.org")
		if err != nil {
			return err
		}
		o.email = value
	}
	o.email = strings.TrimSpace(o.email)
	if !validEmailish(o.email) {
		return fmt.Errorf("invalid email %q", o.email)
	}
	username := o.email

	kc := keycloak.New(publicURL, admin, adminPass)
	sameRealm := portalRealm == speciesRealm
	type target struct {
		label  string
		realm  string
		exists bool
	}
	targets := []*target{{label: "Species realm", realm: speciesRealm}}
	if !sameRealm {
		targets = append(targets, &target{label: "Portal realm", realm: portalRealm})
	}

	for _, t := range targets {
		exists, err := kc.RealmExists(ctx, t.realm)
		if err != nil {
			if o.dryRun {
				continue
			}
			return fmt.Errorf("read realm %s: %w", t.realm, err)
		}
		if !exists {
			if o.dryRun {
				continue
			}
			if t.realm == speciesRealm {
				return fmt.Errorf("realm %q does not exist; create it first with: emobase keycloak config-species %s --origin <species URL>", t.realm, o.species)
			}
			return fmt.Errorf("portal realm %q does not exist; start the portal or run emobase bootstrap", t.realm)
		}
		user, err := kc.UserByUsername(ctx, t.realm, username)
		if err != nil {
			if o.dryRun {
				continue
			}
			return fmt.Errorf("read user in %s: %w", t.realm, err)
		}
		t.exists = user != nil
	}

	reset := o.resetPassword || o.password != ""
	for _, t := range targets {
		if t.exists && !reset {
			return fmt.Errorf("user %q already exists in realm %q; pass --reset-password (or --password) to set a new shared password", username, t.realm)
		}
	}

	displayPassword := o.password
	if o.password == "" {
		switch {
		case o.dryRun:
			displayPassword = "(generated)"
		case a.Yes:
			o.password, err = randomToken(24)
			if err != nil {
				return err
			}
			displayPassword = o.password
		default:
			o.password, err = promptPassword(cmd, fmt.Sprintf("Password for %s (leave empty to generate)", username))
			if err != nil {
				return err
			}
			if o.password == "" {
				o.password, err = randomToken(24)
				if err != nil {
					return err
				}
			}
			displayPassword = o.password
		}
	}

	if !o.dryRun {
		for _, t := range targets {
			if t.exists {
				if err := kc.ResetUserPassword(ctx, t.realm, username, o.password, true); err != nil {
					return fmt.Errorf("reset password in %s: %w", t.realm, err)
				}
			} else {
				if err := kc.CreateUser(ctx, t.realm, username, o.email, o.password, true); err != nil {
					return fmt.Errorf("create user in %s: %w", t.realm, err)
				}
			}
		}
	}

	out := cmd.OutOrStdout()
	fmt.Fprintln(out)
	fmt.Fprintln(out, title("Coordinator accounts"))
	for _, t := range targets {
		fmt.Fprintf(out, "%s %s: %s\n", t.label, t.realm, coordinatorLabel(t.exists, o.dryRun))
	}
	if sameRealm {
		fmt.Fprintln(out, muted(fmt.Sprintf("Species and portal share realm %s; one account serves both.", speciesRealm)))
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "Email / username: %s\n", o.email)
	fmt.Fprintf(out, "Password: %s %s\n", displayPassword, muted("(temporary)"))
	fmt.Fprintln(out, muted("Keycloak asks for a new password at first sign-in."))
	return nil
}

// resolveSpeciesRealm applies the species-code default unless a realm is
// supplied explicitly.
func resolveSpeciesRealm(species, override string) (string, error) {
	realm := strings.TrimSpace(override)
	if realm == "" {
		slug := speciesSlug(species)
		if slug == "" {
			return "", fmt.Errorf("invalid species code %q", species)
		}
		realm = "emobase-" + slug
	}
	if !validKeycloakName(realm) {
		return "", fmt.Errorf("invalid species realm %q", realm)
	}
	return realm, nil
}

func validEmailish(value string) bool {
	if value == "" || strings.ContainsAny(value, " \t\r\n") {
		return false
	}
	at := strings.LastIndex(value, "@")
	return at > 0 && at < len(value)-1
}

func coordinatorLabel(existed, dryRun bool) string {
	switch {
	case dryRun && existed:
		return "would reset password"
	case dryRun:
		return "would be created"
	case existed:
		return "exists, password reset"
	default:
		return "created"
	}
}
