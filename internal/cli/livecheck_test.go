package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-cli/internal/checks"
	"github.com/EMOBase/emobase-cli/internal/envfile"
	"github.com/EMOBase/emobase-cli/internal/workspace"
)

func TestKeycloakProbeHint(t *testing.T) {
	cases := []struct {
		name  string
		out   string
		cause string
		hint  string
	}{
		{
			name:  "tls",
			out:   "UNABLE_TO_VERIFY_LEAF_SIGNATURE",
			cause: "does not trust the TLS certificate",
			hint:  "KEYCLOAK_INTERNAL_URL=http://host.docker.internal:9080/keycloak",
		},
		{
			name:  "dns",
			out:   "ENOTFOUND",
			cause: "cannot resolve",
			hint:  "host.docker.internal",
		},
		{
			name:  "refused",
			out:   "ECONNREFUSED",
			cause: "cannot connect",
			hint:  "portal Keycloak is running",
		},
		{
			name:  "status",
			out:   "status 404",
			cause: "answered status 404",
			hint:  "/realms/ibb",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cause, hint := keycloakProbeHint(tc.out, "ibeetlebase.emobase.test", "ibb", "http://host.docker.internal:9080/keycloak")
			if !strings.Contains(cause, tc.cause) {
				t.Fatalf("cause = %q, want %q", cause, tc.cause)
			}
			if !strings.Contains(hint, tc.hint) {
				t.Fatalf("hint = %q, want %q", hint, tc.hint)
			}
		})
	}
}

func TestNeededDatabasesScopesKeycloakToPortal(t *testing.T) {
	mkStack := func(role workspace.Role, name, env string) *workspace.Stack {
		return &workspace.Stack{
			Role: role, Name: name, Dir: "/srv/" + name,
			Env: envfile.Parse("/srv/"+name+"/.env", env), EnvPath: "/srv/" + name + "/.env",
		}
	}
	species := mkStack(workspace.RoleSpecies, "Tcas", "DIRECTUS_DB_DATABASE=directus_tcas\n")

	only := neededDatabases(&workspace.Workspace{Species: []*workspace.Stack{species}})
	wantOnly := map[string]string{"directus_tcas": "species:Tcas"}
	if !reflect.DeepEqual(only, wantOnly) {
		t.Fatalf("species-only needed = %v, want %v (no keycloak database)", only, wantOnly)
	}

	portal := mkStack(workspace.RolePortal, "portal", "EMOBASE_GENOMICS_MYSQL__DATABASE=emobase_genomics\n")
	withPortal := neededDatabases(&workspace.Workspace{Portal: portal, Species: []*workspace.Stack{species}})
	wantPortal := map[string]string{
		"keycloak":         "portal",
		"emobase_genomics": "portal",
		"directus_tcas":    "species:Tcas",
	}
	if !reflect.DeepEqual(withPortal, wantPortal) {
		t.Fatalf("with-portal needed = %v, want %v", withPortal, wantPortal)
	}
}

func TestDoctorSummaryMentionsLiveChecks(t *testing.T) {
	static := renderDoctor(&checks.Report{}, nil, false, false, false, "")
	if !strings.Contains(static, "configuration is consistent") {
		t.Fatalf("static summary = %q", static)
	}
	live := renderDoctor(&checks.Report{}, nil, false, false, true, "")
	if !strings.Contains(live, "configuration and live checks passed") {
		t.Fatalf("live summary = %q", live)
	}
}
