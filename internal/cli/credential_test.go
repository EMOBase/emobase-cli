package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func runCLI(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := New()
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		// The app silences Cobra's own error output; surface the error text so
		// tests can assert on it.
		if errb.Len() == 0 {
			fmt.Fprint(&errb, err.Error())
		}
		return out.String(), errb.String(), 1
	}
	return out.String(), errb.String(), 0
}

// credentialFixture builds a workspace where the portal and one species share
// realm ibb with divergent COCO_PASSWORD copies, and a second species owns
// realm ibb_dmel. Realm ibb still has a legacy temporary seed password;
// ibb_dmel has a stored permanent one.
func credentialFixture(t *testing.T) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/protocol/openid-connect/token"):
			fmt.Fprint(w, `{"access_token":"test-token","expires_in":300}`)
		case r.URL.Path == "/admin/realms/ibb/users":
			fmt.Fprint(w, `[{"id":"u-portal","username":"coco"}]`)
		case r.URL.Path == "/admin/realms/ibb/users/u-portal":
			fmt.Fprint(w, `{"id":"u-portal","username":"coco","requiredActions":["UPDATE_PASSWORD"]}`)
		case r.URL.Path == "/admin/realms/ibb_dmel/users":
			fmt.Fprint(w, `[{"id":"u-dmel","username":"coco"}]`)
		case r.URL.Path == "/admin/realms/ibb_dmel/users/u-dmel":
			fmt.Fprint(w, `{"id":"u-dmel","username":"coco","requiredActions":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	root := t.TempDir()
	mkCLIStack(t, root, "emobase-infra", testInfraCompose, strings.Join([]string{
		"EMOBASE_INFRA_NETWORK=emobase-infra",
		"MYSQL_ROOT_PASSWORD=root-secret",
		"",
	}, "\n"))
	mkCLIStack(t, root, "emobase-portal-deploy", testPortalCompose, strings.Join([]string{
		"PUBLIC_SERVER=http://localhost:9080",
		"EMOBASE_GENOMICS_MYSQL__DATABASE=emobase_genomics",
		"KEYCLOAK_PUBLIC_URL=" + srv.URL,
		"KEYCLOAK_INTERNAL_URL=http://keycloak:8080/keycloak",
		"KEYCLOAK_ADMIN=admin",
		"KEYCLOAK_ADMIN_PASSWORD=admin-pass",
		"KEYCLOAK_REALM=ibb",
		"KEYCLOAK_CLIENT_ID=ibb-client",
		"KEYCLOAK_CLIENT_SECRET=super-secret",
		"COCO_USERNAME=coco",
		"COCO_PASSWORD=portal-seed-123",
		"",
	}, "\n"))
	mkCLIStack(t, root, "emobase-deploy-tcas", testSpeciesCompose, strings.Join([]string{
		"MAIN_SPECIES=Tcas",
		"PUBLIC_SERVER=http://localhost:9090",
		"EMOBASE_ES_INDEX_PREFIX=tcas",
		"KEYCLOAK_REALM=ibb",
		"KEYCLOAK_CLIENT_ID=ibb-client",
		"KEYCLOAK_CLIENT_SECRET=super-secret",
		"COCO_USERNAME=coco",
		"COCO_PASSWORD=tcas-own-copy",
		"",
	}, "\n"))
	mkCLIStack(t, root, "emobase-deploy-dmel", testSpeciesCompose, strings.Join([]string{
		"MAIN_SPECIES=Dmel",
		"PUBLIC_SERVER=http://localhost:9091",
		"EMOBASE_ES_INDEX_PREFIX=dmel",
		"KEYCLOAK_REALM=ibb_dmel",
		"KEYCLOAK_CLIENT_ID=ibb-dmel-client",
		"KEYCLOAK_CLIENT_SECRET=dmel-secret",
		"COCO_USERNAME=coco",
		"COCO_PASSWORD=dmel-seed-456",
		"",
	}, "\n"))
	return root
}

func TestCredentialListHidesPasswords(t *testing.T) {
	root := credentialFixture(t)
	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	for _, secret := range []string{"portal-seed-123", "dmel-seed-456", "tcas-own-copy", "admin-pass"} {
		if strings.Contains(out, secret) {
			t.Errorf("fleet view leaked %q:\n%s", secret, out)
		}
	}
	for _, want := range []string{"coco", "ibb", "ibb_dmel", "Tcas", "portal", "keycloak", "admin", "state"} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	// Only the realm with divergent copies gets a note, and it never picks an
	// owner: several checkouts simply share the realm.
	if !strings.Contains(out, "checkouts sharing realm ibb store different COCO_PASSWORD values") {
		t.Errorf("expected a divergence note for realm ibb:\n%s", out)
	}
	if strings.Contains(out, "realm ibb_dmel store different") {
		t.Errorf("realm ibb_dmel has one checkout and must not be flagged:\n%s", out)
	}
	if strings.Contains(out, "joined") || strings.Contains(out, "authoritative") {
		t.Errorf("output must not model an owner:\n%s", out)
	}
}

func TestCredentialListOmitsStateColumnWhenHealthy(t *testing.T) {
	out := renderCredentialList([]credentialRow{
		{Stack: "portal", Realm: "emobase-portal", User: "coco", Seed: string(stateStored), Source: "/srv/emobase/portal"},
		{Stack: "Tcas", Realm: "emobase-tcas", User: "coco", Seed: string(stateStored), Source: "/srv/emobase/Tcas"},
	})
	if strings.Contains(out, "state") {
		t.Errorf("healthy fleet view must omit the state column:\n%s", out)
	}
	for _, want := range []string{"portal", "emobase-portal", "Tcas", "emobase-tcas"} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}

func TestCredentialListShowsStateColumnWhenNeeded(t *testing.T) {
	out := renderCredentialList([]credentialRow{
		{Stack: "portal", Realm: "emobase-portal", User: "coco", Seed: string(stateStored), Source: "/srv/emobase/portal"},
		{Stack: "Lsta", Realm: "emobase-lsta", User: "coco", Seed: string(stateTemporary), Source: "/srv/emobase/Lsta"},
	})
	for _, want := range []string{"state", "temporary"} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}

func TestCredentialNamedStackPrintsItsOwnCopy(t *testing.T) {
	root := credentialFixture(t)
	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show", "tcas")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if !strings.Contains(out, "tcas-own-copy") {
		t.Errorf("expected this checkout's own value:\n%s", out)
	}
	if strings.Contains(out, "portal-seed-123") {
		t.Errorf("must not substitute another checkout's copy:\n%s", out)
	}
	// The detail view stays short: no stack, realm, source or divergence
	// commentary.
	for _, noise := range []string{"stack:", "realm:", "source:", "note:"} {
		if strings.Contains(out, noise) {
			t.Errorf("unexpected %q in the detail view:\n%s", noise, out)
		}
	}
	if lines := strings.Count(strings.TrimSpace(out), "\n") + 1; lines > 3 {
		t.Errorf("expected at most three lines, got %d:\n%s", lines, out)
	}
}

func TestCredentialUnknownStateShowsStoredPassword(t *testing.T) {
	cases := []struct {
		name          string
		note          string
		noLocalPortal bool
		want          []string
		notWant       []string
	}{
		{
			name:          "remote keycloak without a local portal",
			note:          "no local portal checkout, so the remote Keycloak at https://portal.example.org/keycloak cannot be inspected from here",
			noLocalPortal: true,
			want: []string{
				"user:     coco",
				"password: stored-secret",
			},
			notWant: []string{"could not be verified", "remote Keycloak", "no local portal", "portal host", "unreachable", "admin credentials missing"},
		},
		{
			name: "local portal but Keycloak could not be read",
			note: "Keycloak could not be read",
			want: []string{
				"password: stored-secret",
				"could not be verified (Keycloak could not be read)",
				"portal host",
			},
			notWant: []string{"remote Keycloak", "no local portal"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := credentialRow{
				Stack: "Tcas", Realm: "emobase-tcas", User: "coco",
				Seed: string(stateUnknown), Password: "stored-secret", VerifyNote: tc.note, NoLocalPortal: tc.noLocalPortal,
			}
			out := renderCredentialDetail(row, "")
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("output is missing %q:\n%s", want, out)
				}
			}
			for _, unwanted := range tc.notWant {
				if strings.Contains(out, unwanted) {
					t.Errorf("output unexpectedly contains %q:\n%s", unwanted, out)
				}
			}
		})
	}
}

func TestCredentialShowSpeciesOnlyPrintsOnlyStoredLogin(t *testing.T) {
	root := t.TempDir()
	mkCLIStack(t, root, "emobase-infra", testInfraCompose, "EMOBASE_INFRA_NETWORK=emobase-infra\nMYSQL_ROOT_PASSWORD=root-secret\n")
	mkCLIStack(t, root, "emobase-deploy-tcas", testSpeciesCompose, strings.Join([]string{
		"MAIN_SPECIES=Tcas",
		"PUBLIC_SERVER=https://tcas.example.org",
		"EMOBASE_ES_INDEX_PREFIX=tcas",
		"KEYCLOAK_PUBLIC_URL=https://portal.example.org/keycloak",
		"KEYCLOAK_REALM=emobase-tcas",
		"KEYCLOAK_CLIENT_ID=tcas-client",
		"KEYCLOAK_CLIENT_SECRET=tcas-secret",
		"COCO_USERNAME=coco-test",
		"COCO_PASSWORD=remote-seed-secret",
		"",
	}, "\n"))

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show", "tcas")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	for _, want := range []string{
		"user:     coco-test",
		"password: remote-seed-secret",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	if lines := strings.Count(strings.TrimSpace(out), "\n") + 1; lines != 2 {
		t.Errorf("expected only the user and password lines, got %d:\n%s", lines, out)
	}
	for _, unwanted := range []string{"could not be verified", "cannot be inspected", "portal host", "unreachable", "admin credentials missing"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("output unexpectedly contains %q:\n%s", unwanted, out)
		}
	}
}

func TestCredentialStoredStateShowsStoredPassword(t *testing.T) {
	root := credentialFixture(t)
	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show", "dmel")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if !strings.Contains(out, "coco") {
		t.Errorf("expected the username:\n%s", out)
	}
	if !strings.Contains(out, "password: dmel-seed-456") {
		t.Errorf("expected the stored password:\n%s", out)
	}
	if strings.Contains(out, "(stored)") || strings.Contains(out, "already changed at first sign-in") {
		t.Errorf("stored state must not add labels or first-sign-in wording:\n%s", out)
	}
	// The reset hint is conditional and names the CLI command.
	if !strings.Contains(out, "If it no longer works, reset it to the stored value: emobase credential reset Dmel") {
		t.Errorf("reset hint is missing:\n%s", out)
	}
}

func TestCredentialJSONOmitsPasswordForFleet(t *testing.T) {
	root := credentialFixture(t)
	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "--json", "credential", "show")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if strings.Contains(out, "\"password\"") {
		t.Errorf("fleet JSON must not contain a password field:\n%s", out)
	}
	if !strings.Contains(out, "\"stack\"") {
		t.Errorf("expected credential rows:\n%s", out)
	}
}

// TestCredentialStackRefForms covers the accepted ways to name a stack: the
// fleet table label, the checkout name, the species code and (case-insensitive)
// the MAIN_SPECIES value.
func TestCredentialStackRefForms(t *testing.T) {
	root := credentialFixture(t)
	for _, ref := range []string{
		"species:emobase-deploy-tcas",
		"emobase-deploy-tcas",
		"tcas",
		"Tcas",
	} {
		t.Run(ref, func(t *testing.T) {
			out, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show", ref)
			if code != 0 {
				t.Fatalf("exit = %d, stderr = %s", code, errb)
			}
			if !strings.Contains(out, "tcas-own-copy") {
				t.Errorf("ref %q did not resolve to the tcas checkout:\n%s", ref, out)
			}
		})
	}
}

func TestCredentialUnknownStackFails(t *testing.T) {
	root := credentialFixture(t)
	_, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show", "nope")
	if code == 0 {
		t.Fatal("expected a non-zero exit for an unknown stack")
	}
	if !strings.Contains(errb, "no stack matches") {
		t.Fatalf("stderr = %s", errb)
	}
}

func TestCredentialKeycloakPrintsAdminLogin(t *testing.T) {
	root := credentialFixture(t)
	for _, ref := range []string{"keycloak", "infra"} {
		t.Run(ref, func(t *testing.T) {
			out, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show", ref)
			if code != 0 {
				t.Fatalf("exit = %d, stderr = %s", code, errb)
			}
			if !strings.Contains(out, "admin") || !strings.Contains(out, "admin-pass") {
				t.Errorf("expected the Keycloak admin login:\n%s", out)
			}
			if strings.Contains(out, "did not accept") {
				t.Errorf("working admin credentials must not warn:\n%s", out)
			}
		})
	}
}

func TestCredentialInfraReportsRejectedAdminLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	root := t.TempDir()
	mkCLIStack(t, root, "emobase-infra", testInfraCompose, strings.Join([]string{
		"EMOBASE_INFRA_NETWORK=emobase-infra",
		"MYSQL_ROOT_PASSWORD=root-secret",
		"",
	}, "\n"))
	mkCLIStack(t, root, "emobase-portal-deploy", testPortalCompose, strings.Join([]string{
		"KEYCLOAK_PUBLIC_URL=" + srv.URL,
		"KEYCLOAK_ADMIN=admin",
		"KEYCLOAK_ADMIN_PASSWORD=stale-admin-pass",
		"",
	}, "\n"))

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show", "infra")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if !strings.Contains(out, "stale-admin-pass") {
		t.Errorf("a named stack still prints the stored value:\n%s", out)
	}
	if !strings.Contains(out, "did not accept") {
		t.Errorf("expected a rejection notice:\n%s", out)
	}
}

// TestCredentialStoredSeedShowsDivergenceWarning pins that a stored seed still
// counts as potentially live, so differing copies are worth flagging.
func TestCredentialStoredSeedShowsDivergenceWarning(t *testing.T) {
	row := credentialRow{
		Stack: "species:emobase-deploy-lsta", Realm: "emobase-portal", User: "coco",
		Seed: string(stateStored), Source: "/srv/emobase/emobase-deploy-lsta",
		CopyDiffers: true, Password: "stored-seed",
	}
	if out := renderCredentialDetail(row, "https://auth.example.org/keycloak/admin/"); !strings.Contains(out, "stored-seed") {
		t.Errorf("a stored seed should show the stored copy:\n%s", out)
	}
	if out := renderCredentialList([]credentialRow{row}); !strings.Contains(out, "store different COCO_PASSWORD") {
		t.Errorf("stored seed must carry a divergence note:\n%s", out)
	}
}

// TestCredentialJSONDetailIncludesStoredPassword pins the state names for
// --json: a legacy temporary seed is "temporary"; a stored seed has no seed
// field at all.
func TestCredentialJSONDetailIncludesStoredPassword(t *testing.T) {
	root := credentialFixture(t)

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "--json", "credential", "show", "tcas")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if !strings.Contains(out, "tcas-own-copy") || !strings.Contains(out, "\"seed\": \"temporary\"") {
		t.Errorf("temporary seed should expose the password and state in JSON:\n%s", out)
	}

	out, errb, code = runCLI(t, "--workspace", root, "--no-color", "--json", "credential", "show", "dmel")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if !strings.Contains(out, "dmel-seed-456") || strings.Contains(out, "\"seed\"") {
		t.Errorf("stored seed should expose the password without a seed field:\n%s", out)
	}
}

// TestCredentialIdenticalCopiesAreNotFlagged is the counterpart of the
// divergence check: when a shared realm's copies agree, there is nothing to
// report and no owner to name.
func TestCredentialIdenticalCopiesAreNotFlagged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/protocol/openid-connect/token"):
			fmt.Fprint(w, `{"access_token":"test-token","expires_in":300}`)
		case strings.HasSuffix(r.URL.Path, "/users"):
			fmt.Fprint(w, `[{"id":"u1","username":"coco"}]`)
		case strings.Contains(r.URL.Path, "/users/u1"):
			fmt.Fprint(w, `{"id":"u1","username":"coco","requiredActions":["UPDATE_PASSWORD"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	root := t.TempDir()
	mkCLIStack(t, root, "emobase-infra", testInfraCompose, strings.Join([]string{
		"KEYCLOAK_PUBLIC_URL=" + srv.URL,
		"KEYCLOAK_ADMIN=admin",
		"KEYCLOAK_ADMIN_PASSWORD=admin-pass",
		"",
	}, "\n"))
	for _, name := range []string{"emobase-deploy-aaa", "emobase-deploy-zzz"} {
		mkCLIStack(t, root, name, testSpeciesCompose, strings.Join([]string{
			"KEYCLOAK_REALM=ibb_shared",
			"KEYCLOAK_CLIENT_ID=ibb-shared",
			"KEYCLOAK_CLIENT_SECRET=shared-secret",
			"COCO_USERNAME=coco",
			"COCO_PASSWORD=same-seed",
			"",
		}, "\n"))
	}

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "credential", "show")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if strings.Contains(out, "different COCO_PASSWORD") {
		t.Errorf("identical copies must not be flagged:\n%s", out)
	}
	if !strings.Contains(out, "ibb_shared") {
		t.Errorf("expected both stacks to be listed under the shared realm:\n%s", out)
	}
}

func TestCredentialResetUsesStoredPassword(t *testing.T) {
	var reset map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/protocol/openid-connect/token"):
			fmt.Fprint(w, `{"access_token":"test-token","expires_in":300}`)
		case r.Method == http.MethodGet && r.URL.Path == "/admin/realms/emobase-tcas/users":
			fmt.Fprint(w, `[{"id":"u1","username":"coco"}]`)
		case r.Method == http.MethodGet && r.URL.Path == "/admin/realms/emobase-tcas/users/u1":
			fmt.Fprint(w, `{"id":"u1","username":"coco","requiredActions":[]}`)
		case r.Method == http.MethodPut && r.URL.Path == "/admin/realms/emobase-tcas/users/u1/reset-password":
			if err := json.NewDecoder(r.Body).Decode(&reset); err != nil {
				t.Errorf("decode reset body: %v", err)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	root := t.TempDir()
	mkCLIStack(t, root, "emobase-portal-deploy", testPortalCompose, strings.Join([]string{
		"KEYCLOAK_PUBLIC_URL=" + srv.URL,
		"KEYCLOAK_ADMIN=admin",
		"KEYCLOAK_ADMIN_PASSWORD=admin-pass",
		"KEYCLOAK_REALM=emobase-portal",
		"",
	}, "\n"))
	mkCLIStack(t, root, "emobase-deploy-tcas", testSpeciesCompose, strings.Join([]string{
		"MAIN_SPECIES=Tcas",
		"KEYCLOAK_REALM=emobase-tcas",
		"KEYCLOAK_CLIENT_ID=emobase-tcas-client",
		"KEYCLOAK_CLIENT_SECRET=secret",
		"COCO_USERNAME=coco",
		"COCO_PASSWORD=stored-secret",
		"",
	}, "\n"))

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "--yes", "credential", "reset", "tcas")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	for _, want := range []string{
		"Reset coco in realm emobase-tcas to the stored COCO_PASSWORD",
		"emobase credential show Tcas",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	if reset["type"] != "password" || reset["value"] != "stored-secret" || reset["temporary"] != false {
		t.Fatalf("reset body = %#v", reset)
	}
}
