package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/EMOBase/emobase-cli/internal/keycloak"
	"github.com/EMOBase/emobase-cli/internal/ui"
	"github.com/EMOBase/emobase-cli/internal/workspace"
	"github.com/spf13/cobra"
)

type credentialState string

const (
	stateTemporary credentialState = "temporary"
	// stateStored is the healthy case: Keycloak has no pending password change.
	// It renders as an empty cell and is omitted from JSON.
	stateStored  credentialState = ""
	stateMissing credentialState = "missing"
	stateUnknown credentialState = "unknown"
)

// credentialRow is the render model for both views and for --json. Password is
// populated only for the single-stack view.
type credentialRow struct {
	Stack       string `json:"stack"`
	Realm       string `json:"realm"`
	User        string `json:"user"`
	Seed        string `json:"seed,omitempty"`
	Source      string `json:"source"`
	CopyDiffers bool   `json:"copies_differ,omitempty"`
	Password    string `json:"password,omitempty"`
	// VerifyNote explains an unknown seed state; it is render-only and
	// never serialized.
	VerifyNote string `json:"-"`
	// NoLocalPortal marks a workspace without a portal checkout. The seed
	// state then cannot be verified from here by design, so the detail
	// view prints no verification commentary.
	NoLocalPortal bool `json:"-"`
}

// seedKey identifies one seed user. Several checkouts can share a realm, and
// the seed state is a property of the realm/user pair, not of a checkout.
type seedKey struct {
	realm string
	user  string
}

func (a *App) credentialCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "credential",
		Short: "Inspect or reset the seed login credential of each realm",
	}
	cmd.AddCommand(a.credentialShowCmd(), a.credentialResetCmd())
	return cmd
}

func (a *App) credentialShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show [stack|keycloak]",
		Short: "List seed users; name a stack to reveal its password",
		Long: `Without an argument, show lists every stack's seed user and state. The
password itself is only printed when a stack is named, so the fleet view stays
safe to paste into a ticket. 'show keycloak' prints the Keycloak admin
credential from emobase-portal-deploy/.env. 'show infra' is kept as an alias
because the admin credential used to live there.

A stack is accepted as its table label (the species code, or "portal"/"infra"),
its checkout name (emobase-deploy-lsta) or its Compose project name.

Each checkout stores its own COCO_PASSWORD copy. When several checkouts share a
realm those copies can drift; the output flags that rather than picking one as
authoritative, because the file cannot tell which copy Keycloak hashed.

Seed passwords are permanent by default and stored for support access. A legacy
temporary password appears as "temporary" until reset. The detail view prints
the stored value. If it no longer works, run 'emobase credential reset <stack>'
on the portal host to set it back to the stored value.

The state column appears only when a seed needs attention: "temporary" means
Keycloak still requires a password change, "missing" means the user does not
exist, and "unknown" means the seed state could not be verified from this host.
A blank cell means no password change is pending; stored rows also omit the
JSON seed field.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, err := a.Workspace()
			if err != nil {
				return err
			}
			if len(args) == 1 && isKeycloakRef(args[0]) {
				return a.credentialKeycloakDetail(cmd, ws)
			}
			if len(args) == 1 && isInfraRef(ws, args[0]) {
				// Compatibility alias: the Keycloak admin used to live in the
				// infra checkout.
				return a.credentialKeycloakDetail(cmd, ws)
			}
			if len(realmStacks(ws)) == 0 {
				return fmt.Errorf("no portal or species checkout has realm credentials")
			}
			if len(args) == 1 {
				return a.credentialDetail(cmd, ws, args[0])
			}
			return a.credentialList(cmd, ws)
		},
	}
}

func (a *App) credentialResetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reset <stack>",
		Short: "Reset a seed password to the COCO_PASSWORD stored in its checkout",
		Long: `Reset a stack's seed user to the COCO_PASSWORD stored in its .env. Use this
when the stored password no longer works, or to convert an existing temporary
seed password to a permanent one.

The command runs on the portal host because the portal owns Keycloak. It asks
for confirmation; pass --yes to run it unattended.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.credentialReset(cmd, args[0])
		},
	}
}

func (a *App) credentialReset(cmd *cobra.Command, ref string) error {
	ws, err := a.Workspace()
	if err != nil {
		return err
	}
	st := findStack(ws, ref)
	if st == nil {
		return fmt.Errorf("no stack matches %q (try emobase species list)", ref)
	}
	realm, _, _, user, pass, ok := stackRealm(st)
	if !ok {
		return fmt.Errorf("%s has no realm credentials", st.Name)
	}
	if strings.TrimSpace(pass) == "" {
		return fmt.Errorf("%s has no COCO_PASSWORD", st.EnvPath)
	}
	kc := realmAdmin(ws)
	if kc == nil {
		return fmt.Errorf("no Keycloak admin credentials; run this on the portal host")
	}

	rep, err := kc.UserByUsername(cmd.Context(), realm, user)
	if err != nil {
		return fmt.Errorf("read seed user: %w", err)
	}
	if rep == nil {
		return fmt.Errorf("Keycloak has no user %q in realm %q; create it first with emobase keycloak config-species or emobase bootstrap", user, realm)
	}

	if !a.Yes {
		confirmed, err := promptConfirm(cmd, fmt.Sprintf("Reset %s in realm %s to the COCO_PASSWORD stored in %s?", user, realm, st.EnvPath), false)
		if err != nil {
			return err
		}
		if !confirmed {
			fmt.Fprintln(cmd.OutOrStdout(), "Reset cancelled.")
			return nil
		}
	}

	if err := kc.ResetUserPassword(cmd.Context(), realm, user, pass, false); err != nil {
		return fmt.Errorf("reset seed password: %w", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s Reset %s in realm %s to the stored COCO_PASSWORD.\n", ui.OK("OK"), user, realm)
	fmt.Fprintf(cmd.OutOrStdout(), "Run `emobase credential show %s` to print it.\n", credentialLabel(st))
	if copiesDiffer(realmStacks(ws), realm, user, pass) {
		fmt.Fprintln(cmd.OutOrStdout(), muted(fmt.Sprintf("note: other checkouts sharing realm %s store a different COCO_PASSWORD; this reset made %s's copy live.", realm, credentialLabel(st))))
	}
	return nil
}

// realmStacks returns every stack that has realm client credentials, portal
// first, then species in discovery order.
func realmStacks(ws *workspace.Workspace) []*workspace.Stack {
	out := make([]*workspace.Stack, 0, len(ws.Species)+1)
	if ws.Portal != nil {
		if _, _, _, _, _, ok := stackRealm(ws.Portal); ok {
			out = append(out, ws.Portal)
		}
	}
	for _, sp := range ws.Species {
		if _, _, _, _, _, ok := stackRealm(sp); ok {
			out = append(out, sp)
		}
	}
	return out
}

func (a *App) credentialList(cmd *cobra.Command, ws *workspace.Workspace) error {
	rows := a.collectCredentialRows(cmd.Context(), ws)
	if a.JSON {
		return writeCredentialJSON(cmd.OutOrStdout(), ws.Root, rows)
	}
	fmt.Fprint(cmd.OutOrStdout(), renderCredentialList(rows))
	return nil
}

// credentialLabel is the short, typeable name shown in the table and accepted
// by `show`: the role for infra/portal, the species code for a species.
func credentialLabel(st *workspace.Stack) string {
	switch st.Role {
	case workspace.RoleInfra:
		return "infra"
	case workspace.RolePortal:
		return "portal"
	}
	if code, ok := st.Get("MAIN_SPECIES"); ok && strings.TrimSpace(code) != "" {
		return strings.TrimSpace(code)
	}
	return st.Name
}

func (a *App) collectCredentialRows(ctx context.Context, ws *workspace.Workspace) []credentialRow {
	kc := realmAdmin(ws)
	stacks := realmStacks(ws)
	states := map[seedKey]credentialState{}
	rows := make([]credentialRow, 0, len(stacks)+1)

	// The Keycloak admin login is a bootstrap credential too, and it is the one
	// needed to reset a seed password.
	if _, user, _, dir := portalKeycloak(ws); user != "" {
		rows = append(rows, credentialRow{
			Stack:  "keycloak",
			User:   user,
			Source: dir,
		})
	}

	for _, st := range stacks {
		realm, _, _, user, pass, ok := stackRealm(st)
		if !ok {
			continue
		}
		key := seedKey{realm: realm, user: user}
		state, seen := states[key]
		if !seen {
			state, _ = credentialStatus(ctx, kc, realm, user)
			states[key] = state
		}
		rows = append(rows, credentialRow{
			Stack:         credentialLabel(st),
			Realm:         realm,
			User:          user,
			Seed:          string(state),
			VerifyNote:    credentialVerifyNote(ws, st, kc, state),
			NoLocalPortal: ws.Portal == nil,
			Source:        st.Dir,
			// Divergent copies matter while a seed password can still be live.
			// Keycloak cannot verify a stored password, so a stored seed counts
			// as potentially live.
			CopyDiffers: seedCanBeLive(state) && copiesDiffer(stacks, realm, user, pass),
		})
	}
	return rows
}

func (a *App) credentialDetail(cmd *cobra.Command, ws *workspace.Workspace, ref string) error {
	st := findStack(ws, ref)
	if st == nil {
		return fmt.Errorf("no stack matches %q (try emobase species list)", ref)
	}
	realm, _, _, user, pass, ok := stackRealm(st)
	if !ok {
		return fmt.Errorf("%s has no realm credentials", st.Name)
	}

	kc := realmAdmin(ws)
	state, _ := credentialStatus(cmd.Context(), kc, realm, user)
	row := credentialRow{
		Stack:         credentialLabel(st),
		Realm:         realm,
		User:          user,
		Seed:          string(state),
		VerifyNote:    credentialVerifyNote(ws, st, kc, state),
		NoLocalPortal: ws.Portal == nil,
		Source:        st.Dir,
		CopyDiffers:   seedCanBeLive(state) && copiesDiffer(realmStacks(ws), realm, user, pass),
		Password:      pass,
	}

	if a.JSON {
		return writeCredentialJSON(cmd.OutOrStdout(), ws.Root, []credentialRow{row})
	}
	fmt.Fprint(cmd.OutOrStdout(), renderCredentialDetail(row, keycloakAdminURL(ws)))
	return nil
}

// seedCanBeLive reports whether a stored copy could still be the seed password
// Keycloak accepts. Only then is it worth warning that copies disagree.
func seedCanBeLive(state credentialState) bool {
	return state == stateTemporary || state == stateStored || state == stateUnknown
}

// copiesDiffer reports whether another checkout using the same realm and seed
// user stores a different password. It says nothing about which one is live.
func copiesDiffer(stacks []*workspace.Stack, realm, user, pass string) bool {
	for _, other := range stacks {
		r, _, _, u, p, ok := stackRealm(other)
		if !ok || r != realm || u != user {
			continue
		}
		if p != pass {
			return true
		}
	}
	return false
}

// renderCredentialList is the password-free fleet view. It never receives a
// password: collectCredentialRows leaves that field empty by construction.
func renderCredentialList(rows []credentialRow) string {
	var b strings.Builder
	table := make([][]string, 0, len(rows))
	divergent := make([]string, 0)
	seenRealm := map[string]bool{}
	showState := false
	for _, r := range rows {
		if r.Seed != "" {
			showState = true
			break
		}
	}

	for _, r := range rows {
		row := []string{r.Stack, r.Realm, r.User}
		if showState {
			row = append(row, r.Seed)
		}
		row = append(row, filepath.Base(r.Source)+"/.env")
		table = append(table, row)
		if r.CopyDiffers && seedCanBeLive(credentialState(r.Seed)) && !seenRealm[r.Realm] {
			seenRealm[r.Realm] = true
			divergent = append(divergent, r.Realm)
		}
	}

	headers := []string{"stack", "realm", "user", "source"}
	if showState {
		headers = []string{"stack", "realm", "user", "state", "source"}
	}
	fmt.Fprint(&b, ui.Table(headers, table))
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, muted("Name a stack to print its password: emobase credential show <stack>"))
	for _, realm := range divergent {
		fmt.Fprintln(&b, muted(fmt.Sprintf("note: checkouts sharing realm %s store different COCO_PASSWORD values; only one can be live.", realm)))
	}
	return b.String()
}

// renderCredentialDetail prints the seed login for one stack. The stored copy
// is the permanent support credential. The reset hint is only a fallback for
// when that value no longer works.
func renderCredentialDetail(r credentialRow, adminURL string) string {
	var b strings.Builder

	fmt.Fprintf(&b, "user:     %s\n", r.User)
	switch credentialState(r.Seed) {
	case stateTemporary, stateStored:
		fmt.Fprintf(&b, "password: %s\n", r.Password)
		fmt.Fprintln(&b, muted(credentialResetHint(r, adminURL)))
	case stateMissing:
		fmt.Fprintln(&b, "Keycloak has no such user in this realm, so the stored value cannot work.")
	default:
		if r.Password != "" {
			fmt.Fprintf(&b, "password: %s\n", r.Password)
		} else {
			fmt.Fprintln(&b, "No COCO_PASSWORD is stored in this checkout.")
		}
		// Without a local portal the remote Keycloak cannot be inspected
		// from here by design; print only the stored login.
		if !r.NoLocalPortal {
			if note := strings.TrimSpace(r.VerifyNote); note != "" {
				fmt.Fprintf(&b, "The seed password could not be verified (%s).\n", note)
			} else {
				fmt.Fprintln(&b, "The seed password could not be verified from this host.")
			}
			fmt.Fprintln(&b, muted("Check the admin login on the portal host with `emobase credential show keycloak`."))
		}
	}
	return b.String()
}

func credentialResetHint(r credentialRow, adminURL string) string {
	if adminURL != "" {
		return fmt.Sprintf("If it no longer works, reset it to the stored value: emobase credential reset %s", r.Stack)
	}
	return fmt.Sprintf("If it no longer works, reset it at the Keycloak admin console → realm %s → Users → %s → Credentials.", r.Realm, r.User)
}

// renderCredentialAdmin prints the shared Keycloak admin login.
func renderCredentialAdmin(r credentialRow, verifyErr string) string {
	var b strings.Builder

	fmt.Fprintf(&b, "user:     %s\n", r.User)
	fmt.Fprintf(&b, "password: %s\n", r.Password)
	if verifyErr != "" {
		fmt.Fprintln(&b, muted("Keycloak did not accept these credentials: "+verifyErr))
	}
	return b.String()
}

func (a *App) credentialKeycloakDetail(cmd *cobra.Command, ws *workspace.Workspace) error {
	if ws.Portal == nil {
		return fmt.Errorf("no emobase-portal-deploy checkout found; the Keycloak admin credential lives there")
	}
	_, user, pass, dir := portalKeycloak(ws)
	if strings.TrimSpace(user) == "" || pass == "" {
		return fmt.Errorf("%s/.env has no KEYCLOAK_ADMIN / KEYCLOAK_ADMIN_PASSWORD", dir)
	}

	row := credentialRow{
		Stack:    "keycloak",
		User:     user,
		Source:   dir,
		Password: pass,
	}
	if a.JSON {
		return writeCredentialJSON(cmd.OutOrStdout(), ws.Root, []credentialRow{row})
	}

	verifyErr := ""
	if kc := realmAdmin(ws); kc != nil {
		ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
		defer cancel()
		if err := kc.VerifyAdmin(ctx); err != nil {
			verifyErr = err.Error()
		}
	}
	fmt.Fprint(cmd.OutOrStdout(), renderCredentialAdmin(row, verifyErr))
	return nil
}

func isInfraRef(ws *workspace.Workspace, ref string) bool {
	if ws.Infra == nil {
		return false
	}
	ref = strings.TrimSpace(ref)
	return strings.EqualFold(ref, "infra") ||
		strings.EqualFold(ref, ws.Infra.Name) ||
		strings.EqualFold(ref, ws.Infra.Dir)
}

// isKeycloakRef accepts the Keycloak admin credential by name.
func isKeycloakRef(ref string) bool {
	return strings.EqualFold(strings.TrimSpace(ref), "keycloak")
}

// portalKeycloak returns the portal-owned Keycloak credentials. Keycloak moved
// from emobase-infra to emobase-portal-deploy.
func portalKeycloak(ws *workspace.Workspace) (base, admin, pass, dir string) {
	if ws.Portal == nil {
		return "", "", "", ""
	}
	base, _ = ws.Portal.Get("KEYCLOAK_PUBLIC_URL")
	admin, _ = ws.Portal.Get("KEYCLOAK_ADMIN")
	pass, _ = ws.Portal.Get("KEYCLOAK_ADMIN_PASSWORD")
	return strings.TrimSpace(base), strings.TrimSpace(admin), pass, ws.Portal.Dir
}

// keycloakAdminURL points at the admin console of the portal Keycloak, or an
// empty string when the portal checkout does not record it.
func keycloakAdminURL(ws *workspace.Workspace) string {
	base, _, _, _ := portalKeycloak(ws)
	if base == "" {
		return ""
	}
	return strings.TrimRight(base, "/") + "/admin/"
}

func findStack(ws *workspace.Workspace, ref string) *workspace.Stack {
	ref = strings.TrimSpace(ref)
	// Accept the label shown in the fleet table, e.g. species:emobase-deploy-lsta,
	// as well as the checkout name, species code or Compose project name.
	if len(ref) > len("species:") && strings.EqualFold(ref[:len("species:")], "species:") {
		ref = ref[len("species:"):]
	}
	if isInfraRef(ws, ref) {
		return ws.Infra
	}
	if ws.Portal != nil && matchesStackRef(ws.Portal, ref) {
		return ws.Portal
	}
	return ws.FindSpecies(ref)
}

func matchesStackRef(st *workspace.Stack, ref string) bool {
	if strings.EqualFold(st.Name, ref) || strings.EqualFold(st.Dir, ref) {
		return true
	}
	if st.ProjectName != "" && strings.EqualFold(st.ProjectName, ref) {
		return true
	}
	return strings.EqualFold(string(st.Role), ref)
}

// realmAdmin builds an admin client from the portal checkout, which owns the
// Keycloak admin credentials.
func realmAdmin(ws *workspace.Workspace) *keycloak.Client {
	base, admin, pass, _ := portalKeycloak(ws)
	if base == "" || admin == "" || pass == "" {
		return nil
	}
	return keycloak.New(base, admin, pass)
}

// credentialVerifyNote explains an unknown seed state in terms of why it
// could not be verified from this host. A species-only workspace has no
// local portal checkout and therefore no admin credentials to inspect the
// remote Keycloak; that is expected, not a reachability failure.
func credentialVerifyNote(ws *workspace.Workspace, st *workspace.Stack, kc *keycloak.Client, state credentialState) string {
	if state != stateUnknown {
		return ""
	}
	if kc != nil {
		return "Keycloak could not be read"
	}
	if ws == nil || ws.Portal == nil {
		note := "no local portal checkout, so the remote Keycloak cannot be inspected from here"
		if st != nil {
			if base, ok := st.Get("KEYCLOAK_PUBLIC_URL"); ok && strings.TrimSpace(base) != "" {
				note = fmt.Sprintf("no local portal checkout, so the remote Keycloak at %s cannot be inspected from here", strings.TrimRight(strings.TrimSpace(base), "/"))
			}
		}
		return note
	}
	return "emobase-portal-deploy/.env has no complete Keycloak admin credentials"
}

// credentialStatus reports what Keycloak knows about the seed user. UPDATE_PASSWORD
// is the required action that a temporary password sets, so its presence means
// the stored password is still a temporary one. No required action means the
// stored password is treated as the permanent seed value; the answer is per
// realm and user, not per checkout.
func credentialStatus(ctx context.Context, kc *keycloak.Client, realm, user string) (credentialState, string) {
	if kc == nil {
		return stateUnknown, "no Keycloak admin credentials available"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	rep, err := kc.UserByUsername(ctx, realm, user)
	if err != nil {
		return stateUnknown, err.Error()
	}
	if rep == nil {
		return stateMissing, ""
	}
	for _, action := range rep.RequiredActions {
		if strings.EqualFold(action, "UPDATE_PASSWORD") {
			return stateTemporary, ""
		}
	}
	return stateStored, ""
}

func writeCredentialJSON(out io.Writer, root string, rows []credentialRow) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(map[string]any{
		"workspace":   root,
		"credentials": rows,
	})
}
