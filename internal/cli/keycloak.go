package cli

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/EMOBase/emobase-cli/internal/keycloak"
	"github.com/EMOBase/emobase-cli/internal/scaffold"
	"github.com/EMOBase/emobase-cli/internal/ui"
	"github.com/EMOBase/emobase-cli/internal/workspace"
	"github.com/spf13/cobra"
)

// keycloakCmd groups Keycloak administration. Keycloak is hosted by the
// portal, so these commands only run where the portal checkout is present.
func (a *App) keycloakCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keycloak",
		Short: "Manage the portal Keycloak",
		Long: `Manage the Keycloak instance hosted by emobase-portal-deploy.

Realm creation and origin changes require the portal's Keycloak container and
admin credentials, so they are only available on the portal host. A species
server can consume the credentials but cannot manage Keycloak.`,
	}
	cmd.AddCommand(a.keycloakRealmCmd(), a.keycloakConfigSpeciesCmd())
	return cmd
}

func (a *App) keycloakRealmCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "realm",
		Short: "Manage Keycloak realms",
	}
	cmd.AddCommand(a.keycloakRealmCreateCmd(), a.keycloakRealmAddOriginCmd(), a.keycloakRealmCredentialsCmd())
	return cmd
}

type realmCreateOpts struct {
	species, realm, origin, clientID, clientSecret, cocoUser, cocoPass string
	rotateSecret, printEnv, dryRun                                     bool
}

func (a *App) keycloakRealmCreateCmd() *cobra.Command {
	o := &realmCreateOpts{}
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a realm and a client for a site",
		Long: `Create a Keycloak realm, a confidential client and a seed user on the
portal host, then print the block a species .env needs and a ready-to-run
'emobase create species' command for the species server.

The client secret and seed password are generated; they are never prompted.
Use --client-secret or --coco-password only when another system must supply
them. For normal setup and for an existing realm, use
'emobase keycloak config-species <species>': it creates what is missing and
keeps the existing client secret and seed password. Use 'realm credentials' to
browse realms, clients and users without changing them.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runRealmCreate(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.species, "species", "", "species code used for default realm, origin and client names")
	f.StringVar(&o.realm, "realm", "", "realm name (default: emobase-<species>)")
	f.StringVar(&o.origin, "origin", "", "browser origin, for example https://tcas.example.org")
	f.StringVar(&o.clientID, "client-id", "", "client ID (default: <realm>-client)")
	f.StringVar(&o.clientSecret, "client-secret", "", "client secret (generated when omitted)")
	f.StringVar(&o.cocoUser, "coco-username", "", "seed user name (default coco)")
	f.StringVar(&o.cocoPass, "coco-password", "", "seed password (generated when omitted)")
	f.BoolVar(&o.rotateSecret, "rotate-secret", false, "allow an existing realm and replace its client secret")
	f.BoolVar(&o.printEnv, "print-env", false, "print only the .env block")
	f.BoolVar(&o.dryRun, "dry-run", false, "print the commands without changing Keycloak")
	return cmd
}

type realmCredentialsOpts struct {
	species, realm, clientID, origin, cocoUser, cocoPass string
	resetCoco, printEnv                                  bool
}

func (a *App) keycloakRealmCredentialsCmd() *cobra.Command {
	o := &realmCredentialsOpts{}
	cmd := &cobra.Command{
		Use:   "credentials",
		Short: "List realms, clients and users, then print their credentials",
		Long: `List realms, then clients, then users with the arrow keys. Read the
selected client's secret, ask whether to reset the seed password, and print
the block a species or migration needs. If you decline the reset,
COCO_PASSWORD is printed as ********.

Use --realm, --client-id or --coco-username to skip a selection step. Use
--coco-password or --reset-coco-password for unattended runs.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runRealmCredentials(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.species, "species", "", "species code used for the origin and preselection")
	f.StringVar(&o.realm, "realm", "", "realm (skips the realm selection)")
	f.StringVar(&o.clientID, "client-id", "", "client ID (skips the client selection)")
	f.StringVar(&o.origin, "origin", "", "species origin to allow (default from the species .env)")
	f.StringVar(&o.cocoUser, "coco-username", "", "seed user (skips the user selection)")
	f.StringVar(&o.cocoPass, "coco-password", "", "set this seed password without asking")
	f.BoolVar(&o.resetCoco, "reset-coco-password", false, "skip the question and generate a new seed password")
	f.BoolVar(&o.printEnv, "print-env", false, "print only the .env block")
	return cmd
}

func (a *App) runRealmCredentials(cmd *cobra.Command, o *realmCredentialsOpts) error {
	ws, err := a.Workspace()
	if err != nil {
		return err
	}
	if ws.Portal == nil || ws.Portal.MissingEnv {
		return fmt.Errorf("no portal checkout found; read the realm on the portal host")
	}
	ctx := cmd.Context()
	if !keycloakRunning(ctx, ws) {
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

	realmDefault, originDefault := "", ""
	if o.species != "" {
		slug := speciesSlug(o.species)
		if slug == "" {
			return fmt.Errorf("invalid species code %q", o.species)
		}
		realmDefault = "emobase-" + slug
		if sp := ws.FindSpecies(o.species); sp != nil {
			originDefault, _ = sp.Get("PUBLIC_SERVER")
		}
		if originDefault == "" {
			originDefault = speciesOrigin(publicURL, slug)
		}
	}

	kc := keycloak.New(publicURL, admin, adminPass)

	if o.realm == "" {
		realms, err := kc.Realms(ctx)
		if err != nil {
			return fmt.Errorf("list realms: %w", err)
		}
		if len(realms) == 0 {
			return fmt.Errorf("no realms found")
		}
		def := 0
		for i, realm := range realms {
			if realm == realmDefault {
				def = i
				break
			}
		}
		idx, err := promptSelect(cmd, "Realm", realms, def)
		if err != nil {
			return err
		}
		o.realm = realms[idx]
	}
	if !validKeycloakName(o.realm) {
		return fmt.Errorf("invalid realm name %q", o.realm)
	}

	if o.clientID == "" {
		clients, err := kc.Clients(ctx, o.realm)
		if err != nil {
			return fmt.Errorf("list clients: %w", err)
		}
		if len(clients) == 0 {
			return fmt.Errorf("no clients in realm %q", o.realm)
		}
		def := 0
		want := o.realm + "-client"
		for i, client := range clients {
			if client.ClientID == want {
				def = i
				break
			}
		}
		names := make([]string, len(clients))
		for i, client := range clients {
			names[i] = client.ClientID
		}
		idx, err := promptSelect(cmd, "Client", names, def)
		if err != nil {
			return err
		}
		o.clientID = clients[idx].ClientID
	}
	if !validKeycloakName(o.clientID) {
		return fmt.Errorf("invalid client ID %q", o.clientID)
	}

	if o.cocoUser == "" {
		users, err := kc.Users(ctx, o.realm)
		if err != nil {
			return fmt.Errorf("list users: %w", err)
		}
		if len(users) == 0 {
			return fmt.Errorf("no users in realm %q", o.realm)
		}
		def := 0
		for i, user := range users {
			if user.Username == "coco" {
				def = i
				break
			}
		}
		names := make([]string, len(users))
		for i, user := range users {
			names[i] = user.Username
		}
		idx, err := promptSelect(cmd, "User", names, def)
		if err != nil {
			return err
		}
		o.cocoUser = users[idx].Username
	}

	if o.origin == "" {
		o.origin = originDefault
	}
	origin := ""
	if o.origin != "" {
		origin, err = normalizeOrigin(o.origin)
		if err != nil {
			return fmt.Errorf("species origin: %w", err)
		}
	}
	if origin != "" {
		if _, err := kc.AddRedirectURI(ctx, o.realm, o.clientID, origin); err != nil {
			return fmt.Errorf("update client origin: %w", err)
		}
	}

	secret, err := kc.ClientSecret(ctx, o.realm, o.clientID)
	if err != nil {
		return fmt.Errorf("read client secret: %w", err)
	}

	resetPassword := o.cocoPass != ""
	if o.cocoPass == "" && o.resetCoco {
		o.cocoPass, err = randomToken(24)
		if err != nil {
			return err
		}
		resetPassword = true
	}
	if !resetPassword {
		yes, err := promptConfirm(cmd, fmt.Sprintf("Reset password for %s?", o.cocoUser), false)
		if err != nil {
			return err
		}
		if yes {
			o.cocoPass, err = randomToken(24)
			if err != nil {
				return err
			}
			resetPassword = true
		}
	}
	displayPassword := "********"
	if resetPassword {
		if err := kc.ResetUserPassword(ctx, o.realm, o.cocoUser, o.cocoPass); err != nil {
			return fmt.Errorf("reset seed password: %w", err)
		}
		displayPassword = o.cocoPass
	}

	block := fmt.Sprintf(
		"KEYCLOAK_PUBLIC_URL=%s\nKEYCLOAK_REALM=%s\nKEYCLOAK_CLIENT_ID=%s\nKEYCLOAK_CLIENT_SECRET=%s\nCOCO_USERNAME=%s\nCOCO_PASSWORD=%s\n",
		strings.TrimRight(publicURL, "/"), o.realm, o.clientID, secret, o.cocoUser, displayPassword,
	)
	out := cmd.OutOrStdout()
	if o.printEnv {
		fmt.Fprint(out, block)
		return nil
	}
	fmt.Fprintln(out, title("Keycloak credentials"))
	fmt.Fprintf(out, "Realm %s (%s) is ready.\n\n", o.realm, o.clientID)
	fmt.Fprint(out, block)
	if resetPassword {
		if o.species != "" && origin != "" {
			portalURL, _ := ws.Portal.Get("PUBLIC_SERVER")
			portalURL = strings.TrimRight(strings.TrimSpace(portalURL), "/")
			if portalURL != "" {
				fmt.Fprintln(out)
				fmt.Fprintln(out, muted("Next, on the species server:"))
				fmt.Fprintln(out)
				fmt.Fprint(out, speciesCreateCommand(o.species, portalURL, origin, o.realm, o.clientID, secret, o.cocoUser, o.cocoPass))
			}
		}
	} else {
		fmt.Fprintln(out)
		fmt.Fprintln(out, muted("Password was not reset. Use the existing password for "+o.cocoUser+"."))
	}
	return nil
}

type configSpeciesOpts struct {
	species, realm, origin, clientID, clientSecret, cocoUser, cocoPass string
	resetCoco, rotateSecret, printEnv, dryRun                          bool
}

func (a *App) keycloakConfigSpeciesCmd() *cobra.Command {
	o := &configSpeciesOpts{}
	cmd := &cobra.Command{
		Use:   "config-species <species>",
		Short: "Make a species' realm, client and seed user match what it needs",
		Long: `Check a species' Keycloak setup and make it correct. It asks for the
realm, client, origin and seed user, then creates whatever is missing. An
existing client keeps its secret and gains the origin when needed. For an
existing user it asks whether to reset the password. If you decline,
COCO_PASSWORD is printed as ********.

Use this for both a new and an existing installation. 'realm create' is only for
a realm that must not exist yet; 'realm credentials' browses without changing
anything.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.species = args[0]
			return a.runConfigSpecies(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.realm, "realm", "", "realm name (default: emobase-<species>)")
	f.StringVar(&o.clientID, "client-id", "", "client ID (default: <realm>-client)")
	f.StringVar(&o.origin, "origin", "", "browser origin, for example https://tcas.example.org")
	f.StringVar(&o.cocoUser, "coco-username", "", "seed user name (default coco)")
	f.StringVar(&o.cocoPass, "coco-password", "", "set this seed password without asking")
	f.BoolVar(&o.resetCoco, "reset-coco-password", false, "generate a new seed password instead of asking")
	f.BoolVar(&o.rotateSecret, "rotate-secret", false, "replace the secret of an existing client")
	f.BoolVar(&o.printEnv, "print-env", false, "print only the .env block")
	f.BoolVar(&o.dryRun, "dry-run", false, "print the commands without changing Keycloak")
	return cmd
}

func (a *App) runConfigSpecies(cmd *cobra.Command, o *configSpeciesOpts) error {
	ws, err := a.Workspace()
	if err != nil {
		return err
	}
	if ws.Portal == nil || ws.Portal.MissingEnv {
		return fmt.Errorf("no portal checkout found; configure the realm on the portal host")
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

	realmDefault, originDefault := "", ""
	if o.species != "" {
		slug := speciesSlug(o.species)
		if slug == "" {
			return fmt.Errorf("invalid species code %q", o.species)
		}
		realmDefault = "emobase-" + slug
		if sp := ws.FindSpecies(o.species); sp != nil {
			originDefault, _ = sp.Get("PUBLIC_SERVER")
		}
		if originDefault == "" {
			originDefault = speciesOrigin(publicURL, slug)
		}
	}

	if o.realm == "" {
		switch {
		case a.Yes && realmDefault != "":
			o.realm = realmDefault
		case realmDefault != "":
			if err := prompt(cmd, "Realm", realmDefault, &o.realm); err != nil {
				return err
			}
		default:
			value, err := promptRequired(cmd, "Realm", "emobase-tcas")
			if err != nil {
				return err
			}
			o.realm = value
		}
	}
	if !validKeycloakName(o.realm) {
		return fmt.Errorf("invalid realm name %q", o.realm)
	}
	if o.clientID == "" {
		clientDefault := o.realm + "-client"
		if a.Yes {
			o.clientID = clientDefault
		} else if err := prompt(cmd, "Client ID", clientDefault, &o.clientID); err != nil {
			return err
		}
	}
	if !validKeycloakName(o.clientID) {
		return fmt.Errorf("invalid client ID %q", o.clientID)
	}
	if o.origin == "" {
		switch {
		case a.Yes && originDefault != "":
			o.origin = originDefault
		case originDefault != "":
			if err := prompt(cmd, "Species origin", originDefault, &o.origin); err != nil {
				return err
			}
		default:
			value, err := promptRequired(cmd, "Species origin", "https://tcas.example.org")
			if err != nil {
				return err
			}
			o.origin = value
		}
	}
	origin, err := normalizeOrigin(o.origin)
	if err != nil {
		return fmt.Errorf("species origin: %w", err)
	}
	if o.cocoUser == "" {
		if a.Yes {
			o.cocoUser = "coco"
		} else if err := prompt(cmd, "Coco username", "coco", &o.cocoUser); err != nil {
			return err
		}
	}
	if strings.TrimSpace(o.cocoUser) == "" {
		return fmt.Errorf("coco username is required")
	}

	kc := keycloak.New(publicURL, admin, adminPass)
	realmExists, clientExists, userExists := false, false, false
	if o.dryRun {
		if exists, err := kc.RealmExists(ctx, o.realm); err == nil {
			realmExists = exists
			if exists {
				if rep, err := kc.ClientByID(ctx, o.realm, o.clientID); err == nil && rep != nil {
					clientExists = true
				}
				if user, err := kc.UserByUsername(ctx, o.realm, o.cocoUser); err == nil && user != nil {
					userExists = true
				}
			}
		}
	} else {
		realmExists, err = kc.RealmExists(ctx, o.realm)
		if err != nil {
			return fmt.Errorf("read realm: %w", err)
		}
		if realmExists {
			rep, err := kc.ClientByID(ctx, o.realm, o.clientID)
			if err != nil {
				return fmt.Errorf("read client: %w", err)
			}
			clientExists = rep != nil
			user, err := kc.UserByUsername(ctx, o.realm, o.cocoUser)
			if err != nil {
				return fmt.Errorf("read seed user: %w", err)
			}
			userExists = user != nil
		}
	}

	keepSecret := clientExists && !o.rotateSecret
	if keepSecret {
		// The existing secret always wins; --client-secret only supplies a
		// value when the client is created.
		o.clientSecret, err = kc.ClientSecret(ctx, o.realm, o.clientID)
		if err != nil {
			return fmt.Errorf("read client secret: %w", err)
		}
	} else if o.clientSecret == "" {
		o.clientSecret, err = randomToken(32)
		if err != nil {
			return err
		}
	}

	keepPassword := userExists && !o.resetCoco && o.cocoPass == ""
	if keepPassword && !a.Yes && canPrompt(cmd.InOrStdin()) {
		reset, err := promptConfirm(cmd, fmt.Sprintf("Reset password for %s?", o.cocoUser), false)
		if err != nil {
			return err
		}
		keepPassword = !reset
	}
	resetPassword := !keepPassword
	if resetPassword && o.cocoPass == "" {
		o.cocoPass, err = randomToken(24)
		if err != nil {
			return err
		}
	}
	if keepPassword {
		// The script ignores this value, but it still needs a non-empty one.
		o.cocoPass, err = randomToken(24)
		if err != nil {
			return err
		}
	}

	args := []string{
		"--realm", o.realm,
		"--origin", origin,
		"--client-id", o.clientID,
		"--client-secret", o.clientSecret,
		"--coco-username", o.cocoUser,
		"--coco-password", o.cocoPass,
		"--quiet",
	}
	if keepSecret {
		args = append(args, "--keep-secret")
	}
	if keepPassword {
		args = append(args, "--keep-password")
	}
	r := &scaffold.Runner{DryRun: o.dryRun, Stdout: io.Discard, Stderr: cmd.ErrOrStderr()}
	if err := r.Script(ws.Portal.Dir, "./scripts/create-realm.sh", args...); err != nil {
		return fmt.Errorf("configure realm: %w", err)
	}

	displayPassword := o.cocoPass
	if keepPassword {
		displayPassword = "********"
	}
	block := fmt.Sprintf(
		"KEYCLOAK_PUBLIC_URL=%s\nKEYCLOAK_REALM=%s\nKEYCLOAK_CLIENT_ID=%s\nKEYCLOAK_CLIENT_SECRET=%s\nCOCO_USERNAME=%s\nCOCO_PASSWORD=%s\n",
		strings.TrimRight(publicURL, "/"), o.realm, o.clientID, o.clientSecret, o.cocoUser, displayPassword,
	)
	out := cmd.OutOrStdout()
	if o.printEnv {
		fmt.Fprint(out, block)
		return nil
	}
	verb := "Configured"
	if o.dryRun {
		verb = "Would configure"
	}
	fmt.Fprintln(out, title("Keycloak realm"))
	fmt.Fprintf(out, "%s %s (%s) for %s.\n\n", verb, o.realm, o.clientID, origin)
	fmt.Fprintf(out, "Realm:  %s\n", existsLabel(realmExists, "created"))
	fmt.Fprintf(out, "Client: %s\n", existsLabel(clientExists, "created"))
	fmt.Fprintf(out, "User:   %s\n\n", userLabel(userExists, resetPassword))
	fmt.Fprint(out, block)
	if resetPassword {
		if o.species != "" {
			portalURL, _ := ws.Portal.Get("PUBLIC_SERVER")
			portalURL = strings.TrimRight(strings.TrimSpace(portalURL), "/")
			if portalURL != "" {
				fmt.Fprintln(out)
				fmt.Fprintln(out, muted("Next, on the species server:"))
				fmt.Fprintln(out)
				fmt.Fprint(out, speciesCreateCommand(o.species, portalURL, origin, o.realm, o.clientID, o.clientSecret, o.cocoUser, o.cocoPass))
			}
		}
	} else {
		fmt.Fprintln(out)
		fmt.Fprintln(out, muted("Password was not reset. Use the existing password for "+o.cocoUser+"."))
	}
	return nil
}

func existsLabel(existed bool, created string) string {
	if existed {
		return "already exists"
	}
	return created
}

func userLabel(existed, reset bool) string {
	switch {
	case !existed:
		return "created"
	case reset:
		return "exists, password reset"
	default:
		return "exists, password unchanged"
	}
}

func (a *App) runRealmCreate(cmd *cobra.Command, o *realmCreateOpts) error {
	ws, err := a.Workspace()
	if err != nil {
		return err
	}
	if ws.Portal == nil || ws.Portal.MissingEnv {
		return fmt.Errorf("no portal checkout found; create the realm on the portal host")
	}
	ctx := cmd.Context()
	if !o.dryRun && !keycloakRunning(ctx, ws) {
		return portalNotRunningError(cmd, ws)
	}
	publicURL, _ := ws.Portal.Get("KEYCLOAK_PUBLIC_URL")
	if strings.TrimSpace(publicURL) == "" {
		return fmt.Errorf("%s has no KEYCLOAK_PUBLIC_URL", ws.Portal.EnvPath)
	}

	realmDefault, originDefault := "", ""
	if o.species != "" {
		slug := speciesSlug(o.species)
		if slug == "" {
			return fmt.Errorf("invalid species code %q", o.species)
		}
		realmDefault = "emobase-" + slug
		if sp := ws.FindSpecies(o.species); sp != nil {
			originDefault, _ = sp.Get("PUBLIC_SERVER")
		}
		if originDefault == "" {
			originDefault = speciesOrigin(publicURL, slug)
		}
	}

	if o.realm == "" {
		if a.Yes {
			o.realm = realmDefault
		} else if realmDefault != "" {
			if err := prompt(cmd, "Realm", realmDefault, &o.realm); err != nil {
				return err
			}
		} else {
			value, err := promptRequired(cmd, "Realm", "emobase-tcas")
			if err != nil {
				return err
			}
			o.realm = value
		}
	}
	if o.realm == "" {
		return fmt.Errorf("--realm is required when --species is not given")
	}
	if !validKeycloakName(o.realm) {
		return fmt.Errorf("invalid realm name %q", o.realm)
	}
	if o.origin == "" {
		if a.Yes {
			o.origin = originDefault
		} else if originDefault != "" {
			if err := prompt(cmd, "Species origin", originDefault, &o.origin); err != nil {
				return err
			}
		} else {
			value, err := promptRequired(cmd, "Species origin", "https://tcas.example.org")
			if err != nil {
				return err
			}
			o.origin = value
		}
	}
	if o.origin == "" {
		return fmt.Errorf("--origin is required when it cannot be derived from --species")
	}
	origin, err := normalizeOrigin(o.origin)
	if err != nil {
		return fmt.Errorf("species origin: %w", err)
	}
	if o.clientID == "" {
		clientDefault := o.realm + "-client"
		if a.Yes {
			o.clientID = clientDefault
		} else if err := prompt(cmd, "Client ID", clientDefault, &o.clientID); err != nil {
			return err
		}
	}
	if !validKeycloakName(o.clientID) {
		return fmt.Errorf("invalid client ID %q", o.clientID)
	}
	if o.clientSecret == "" {
		o.clientSecret, err = randomToken(32)
		if err != nil {
			return err
		}
	}
	if o.cocoUser == "" {
		o.cocoUser = "coco"
	}
	if o.cocoPass == "" {
		o.cocoPass, err = randomToken(24)
		if err != nil {
			return err
		}
	}

	args := []string{
		"--realm", o.realm,
		"--origin", origin,
		"--client-id", o.clientID,
		"--client-secret", o.clientSecret,
		"--coco-username", o.cocoUser,
		"--coco-password", o.cocoPass,
		"--quiet",
	}
	if !o.rotateSecret {
		args = append(args, "--create-only")
	}
	r := &scaffold.Runner{DryRun: o.dryRun, Stdout: io.Discard, Stderr: cmd.ErrOrStderr()}
	if err := r.Script(ws.Portal.Dir, "./scripts/create-realm.sh", args...); err != nil {
		return fmt.Errorf("create realm: %w", err)
	}

	block := fmt.Sprintf(
		"KEYCLOAK_PUBLIC_URL=%s\nKEYCLOAK_REALM=%s\nKEYCLOAK_CLIENT_ID=%s\nKEYCLOAK_CLIENT_SECRET=%s\nCOCO_USERNAME=%s\nCOCO_PASSWORD=%s\n",
		strings.TrimRight(publicURL, "/"), o.realm, o.clientID, o.clientSecret, o.cocoUser, o.cocoPass,
	)
	out := cmd.OutOrStdout()
	if o.printEnv {
		fmt.Fprint(out, block)
		return nil
	}
	fmt.Fprintln(out, title("Keycloak realm"))
	if o.dryRun {
		fmt.Fprintf(out, "Would create %s (%s) for %s.\n\n", o.realm, o.clientID, origin)
	} else {
		fmt.Fprintf(out, "Created %s (%s) for %s.\n\n", o.realm, o.clientID, origin)
	}
	fmt.Fprint(out, block)
	if o.species != "" {
		portalURL, _ := ws.Portal.Get("PUBLIC_SERVER")
		portalURL = strings.TrimRight(strings.TrimSpace(portalURL), "/")
		if portalURL != "" {
			fmt.Fprintln(out)
			fmt.Fprintln(out, muted("Next, on the species server:"))
			fmt.Fprintln(out)
			fmt.Fprint(out, speciesCreateCommand(o.species, portalURL, origin, o.realm, o.clientID, o.clientSecret, o.cocoUser, o.cocoPass))
		}
	}
	return nil
}

// speciesCreateCommand renders the remote-species command with the values
// created here, ready to copy to the species server.
func speciesCreateCommand(species, portal, public, realm, clientID, secret, cocoUser, cocoPass string) string {
	args := []struct{ flag, value string }{
		{"--portal-server", portal},
		{"--public-server", public},
		{"--keycloak-realm", realm},
		{"--keycloak-client-id", clientID},
		{"--keycloak-client-secret", secret},
		{"--coco-username", cocoUser},
		{"--coco-password", cocoPass},
	}
	var b strings.Builder
	fmt.Fprintf(&b, "emobase create species %s \\\n", shellQuote(species))
	for i, arg := range args {
		suffix := " \\"
		if i == len(args)-1 {
			suffix = ""
		}
		fmt.Fprintf(&b, "  %s %s%s\n", arg.flag, shellQuote(arg.value), suffix)
	}
	return b.String()
}

// shellQuote makes a value safe to paste into a POSIX shell.
func shellQuote(v string) string {
	if v == "" {
		return "''"
	}
	safe := true
	for _, r := range v {
		if !(r == '-' || r == '_' || r == '.' || r == '/' || r == ':' ||
			r == '@' || r == '+' || r == '=' || r == '%' || r == ',' ||
			r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			safe = false
			break
		}
	}
	if safe {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

type realmOriginOpts struct {
	realm, clientID, origin string
	dryRun                  bool
}

func (a *App) keycloakRealmAddOriginCmd() *cobra.Command {
	o := &realmOriginOpts{}
	cmd := &cobra.Command{
		Use:   "add-origin",
		Short: "Allow another site origin on an existing realm client",
		Long: `Add a browser origin to an existing realm client. The client secret and
seed password are left unchanged.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runRealmAddOrigin(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.realm, "realm", "", "existing realm")
	f.StringVar(&o.clientID, "client-id", "", "existing client ID")
	f.StringVar(&o.origin, "origin", "", "browser origin to allow")
	f.BoolVar(&o.dryRun, "dry-run", false, "print the command without changing Keycloak")
	return cmd
}

func (a *App) runRealmAddOrigin(cmd *cobra.Command, o *realmOriginOpts) error {
	ws, err := a.Workspace()
	if err != nil {
		return err
	}
	if ws.Portal == nil || ws.Portal.MissingEnv {
		return fmt.Errorf("no portal checkout found; update the realm on the portal host")
	}
	ctx := cmd.Context()
	if !o.dryRun && !keycloakRunning(ctx, ws) {
		return portalNotRunningError(cmd, ws)
	}
	if o.realm == "" {
		value, err := promptRequired(cmd, "Realm", "emobase-tcas")
		if err != nil {
			return err
		}
		o.realm = value
	}
	if o.clientID == "" {
		clientDefault := o.realm + "-client"
		if a.Yes {
			o.clientID = clientDefault
		} else if err := prompt(cmd, "Client ID", clientDefault, &o.clientID); err != nil {
			return err
		}
	}
	if o.origin == "" {
		if a.Yes {
			return fmt.Errorf("--origin is required")
		}
		value, err := promptRequired(cmd, "Species origin", "https://tcas.example.org")
		if err != nil {
			return err
		}
		o.origin = value
	}
	origin, err := normalizeOrigin(o.origin)
	if err != nil {
		return fmt.Errorf("species origin: %w", err)
	}
	r := &scaffold.Runner{DryRun: o.dryRun, Stdout: io.Discard, Stderr: cmd.ErrOrStderr()}
	if err := r.Script(ws.Portal.Dir, "./scripts/create-realm.sh",
		"--realm", o.realm,
		"--origin", origin,
		"--client-id", o.clientID,
		"--keep-secret",
		"--keep-password",
		"--existing-only",
		"--quiet",
	); err != nil {
		return fmt.Errorf("add origin: %w", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s %s allows %s\n", ui.OK("OK"), o.clientID, origin)
	return nil
}

// portalNotRunningError explains the actual startup order. The portal cannot
// start before the shared network exists, so telling the operator to run
// `up --only portal` alone is misleading.
func portalNotRunningError(cmd *cobra.Command, ws *workspace.Workspace) error {
	if ws.Infra == nil || ws.Infra.MissingEnv || !infraServiceRunning(cmd.Context(), ws, "mysql") {
		return fmt.Errorf("the shared infrastructure is not running; start it first:\n  emobase up --only infra\nthen:\n  emobase up --only portal")
	}
	return fmt.Errorf("the portal Keycloak is not running; start it with: emobase up --only portal")
}

func validKeycloakName(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
			r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

// speciesOrigin derives the conventional <species>.<portal-host> origin.
func speciesOrigin(portalURL, slug string) string {
	u, err := url.Parse(portalURL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	scheme := u.Scheme
	if scheme == "" {
		scheme = "https"
	}
	host := slug + "." + u.Hostname()
	if port := u.Port(); port != "" {
		host += ":" + port
	}
	return scheme + "://" + host
}

func randomToken(length int) (string, error) {
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(buf)
	if len(encoded) < length {
		return "", fmt.Errorf("random token is too short")
	}
	return encoded[:length], nil
}
