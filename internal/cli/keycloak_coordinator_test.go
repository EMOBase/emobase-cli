package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeKeycloak struct {
	srv     *httptest.Server
	posts   int
	lookups []string
}

// newFakeKeycloak fakes the Keycloak admin API. Every key in realmUsers is an
// existing realm; the value reports whether the coordinator user exists there.
func newFakeKeycloak(t *testing.T, realmUsers map[string]bool) *fakeKeycloak {
	t.Helper()
	f := &fakeKeycloak{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/protocol/openid-connect/token"):
			fmt.Fprint(w, `{"access_token":"test-token","expires_in":300}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/users"):
			f.posts++
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/admin/realms/"):
			rest := strings.TrimPrefix(r.URL.Path, "/admin/realms/")
			parts := strings.SplitN(rest, "/", 2)
			realm := parts[0]
			userExists, known := realmUsers[realm]
			if !known {
				http.NotFound(w, r)
				return
			}
			if len(parts) == 1 {
				fmt.Fprintf(w, `{"realm":%q}`, realm)
				return
			}
			switch {
			case parts[1] == "users":
				f.lookups = append(f.lookups, r.URL.Query().Get("username"))
				if userExists {
					fmt.Fprint(w, `[{"id":"user-id","username":"jdoe@example.org"}]`)
				} else {
					fmt.Fprint(w, `[]`)
				}
			case strings.HasPrefix(parts[1], "users/"):
				fmt.Fprint(w, `{"id":"user-id","username":"jdoe@example.org","requiredActions":[]}`)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func coordinatorFixture(t *testing.T, publicURL, portalRealm string) string {
	t.Helper()
	root := t.TempDir()
	mkCLIStack(t, root, "emobase-portal-deploy", testPortalCompose, strings.Join([]string{
		"PUBLIC_SERVER=http://localhost:9080",
		"KEYCLOAK_PUBLIC_URL=" + publicURL,
		"KEYCLOAK_ADMIN=admin",
		"KEYCLOAK_ADMIN_PASSWORD=admin-pass",
		"KEYCLOAK_REALM=" + portalRealm,
		"",
	}, "\n"))
	return root
}

func TestAddCoordinatorDryRun(t *testing.T) {
	fake := newFakeKeycloak(t, map[string]bool{
		"emobase-tcas":   false,
		"emobase-portal": false,
	})
	root := coordinatorFixture(t, fake.srv.URL, "emobase-portal")

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "--yes",
		"keycloak", "add-coordinator", "Tcas",
		"--email", "jdoe@example.org", "--dry-run")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	for _, want := range []string{
		"Species realm emobase-tcas: would be created",
		"Portal realm emobase-portal: would be created",
		"Email / username: jdoe@example.org",
		"Password: (generated)",
		"Keycloak asks for a new password at first sign-in.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
	if fake.posts != 0 {
		t.Errorf("dry-run made %d create requests", fake.posts)
	}
	for _, lookup := range fake.lookups {
		if lookup != "jdoe@example.org" {
			t.Errorf("lookup used %q instead of the email", lookup)
		}
	}
	if len(fake.lookups) != 2 {
		t.Errorf("lookups = %v, want one per realm", fake.lookups)
	}
}

func TestAddCoordinatorRequiresEmailWithYes(t *testing.T) {
	fake := newFakeKeycloak(t, map[string]bool{
		"emobase-tcas":   false,
		"emobase-portal": false,
	})
	root := coordinatorFixture(t, fake.srv.URL, "emobase-portal")

	_, errb, code := runCLI(t, "--workspace", root, "--no-color", "--yes",
		"keycloak", "add-coordinator", "Tcas", "--dry-run")
	if code == 0 {
		t.Fatal("expected a non-zero exit without an email")
	}
	if !strings.Contains(errb, "--email is required") {
		t.Fatalf("stderr = %s", errb)
	}
}

func TestAddCoordinatorRefusesExisting(t *testing.T) {
	fake := newFakeKeycloak(t, map[string]bool{
		"emobase-tcas":   true,
		"emobase-portal": false,
	})
	root := coordinatorFixture(t, fake.srv.URL, "emobase-portal")

	_, errb, code := runCLI(t, "--workspace", root, "--no-color", "--yes",
		"keycloak", "add-coordinator", "Tcas",
		"--email", "jdoe@example.org", "--dry-run")
	if code == 0 {
		t.Fatal("expected a non-zero exit for an existing user")
	}
	for _, want := range []string{"already exists", "--reset-password"} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr is missing %q:\n%s", want, errb)
		}
	}
}

func TestAddCoordinatorExistingWithPasswordResets(t *testing.T) {
	fake := newFakeKeycloak(t, map[string]bool{
		"emobase-tcas":   true,
		"emobase-portal": true,
	})
	root := coordinatorFixture(t, fake.srv.URL, "emobase-portal")

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "--yes",
		"keycloak", "add-coordinator", "Tcas",
		"--email", "jdoe@example.org", "--password", "s3cret", "--dry-run")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if !strings.Contains(out, "Species realm emobase-tcas: would reset password") ||
		!strings.Contains(out, "Portal realm emobase-portal: would reset password") {
		t.Errorf("existing accounts were not marked for reset:\n%s", out)
	}
	if !strings.Contains(out, "Password: s3cret") {
		t.Errorf("supplied password was not printed:\n%s", out)
	}
}

func TestAddCoordinatorSharedRealm(t *testing.T) {
	fake := newFakeKeycloak(t, map[string]bool{"emobase-portal": false})
	root := coordinatorFixture(t, fake.srv.URL, "emobase-portal")

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "--yes",
		"keycloak", "add-coordinator", "Tcas",
		"--realm", "emobase-portal", "--email", "jdoe@example.org", "--dry-run")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if !strings.Contains(out, "Species realm emobase-portal: would be created") {
		t.Errorf("expected one species-realm account:\n%s", out)
	}
	if strings.Contains(out, "Portal realm emobase-portal:") {
		t.Errorf("shared realm must not be listed twice:\n%s", out)
	}
	if !strings.Contains(out, "one account serves both") {
		t.Errorf("expected the shared-realm note:\n%s", out)
	}
	if len(fake.lookups) != 1 {
		t.Errorf("lookups = %v, want one for the shared realm", fake.lookups)
	}
}

func TestAddCoordinatorRealmOverride(t *testing.T) {
	fake := newFakeKeycloak(t, map[string]bool{
		"emobase-custom": false,
		"emobase-portal": false,
	})
	root := coordinatorFixture(t, fake.srv.URL, "emobase-portal")

	out, errb, code := runCLI(t, "--workspace", root, "--no-color", "--yes",
		"keycloak", "add-coordinator", "Tcas",
		"--realm", "emobase-custom", "--email", "jdoe@example.org", "--dry-run")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errb)
	}
	if !strings.Contains(out, "Species realm emobase-custom: would be created") {
		t.Errorf("realm override was not used:\n%s", out)
	}
}

func TestResolveSpeciesRealm(t *testing.T) {
	cases := []struct {
		species, override, want string
	}{
		{"Tcas", "", "emobase-tcas"},
		{"Tcas", "emobase-shared", "emobase-shared"},
		{"Dmel", "", "emobase-dmel"},
	}
	for _, tc := range cases {
		got, err := resolveSpeciesRealm(tc.species, tc.override)
		if err != nil {
			t.Fatalf("resolveSpeciesRealm(%q, %q): %v", tc.species, tc.override, err)
		}
		if got != tc.want {
			t.Errorf("resolveSpeciesRealm(%q, %q) = %q, want %q", tc.species, tc.override, got, tc.want)
		}
	}
	if _, err := resolveSpeciesRealm("", ""); err == nil {
		t.Error("empty species code should fail")
	}
	if _, err := resolveSpeciesRealm("Tcas", "bad realm"); err == nil {
		t.Error("invalid realm should fail")
	}
}

func TestValidEmailish(t *testing.T) {
	for _, ok := range []string{"jdoe@example.org", "a@b"} {
		if !validEmailish(ok) {
			t.Errorf("%q should be accepted", ok)
		}
	}
	for _, bad := range []string{"", "jdoe", "@example.org", "jdoe@", "a b@example.org"} {
		if validEmailish(bad) {
			t.Errorf("%q should be rejected", bad)
		}
	}
}
