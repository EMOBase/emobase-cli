package cli

import (
	"testing"
)

func TestSpeciesCreateCommand(t *testing.T) {
	got := speciesCreateCommand("Tcas", "https://emobase.test", "https://tcas.emobase.test",
		"emobase-tcas", "emobase-tcas-client", "abc'def", "coco", "p@ss")
	want := "emobase create species Tcas \\\n" +
		"  --portal-server https://emobase.test \\\n" +
		"  --public-server https://tcas.emobase.test \\\n" +
		"  --keycloak-realm emobase-tcas \\\n" +
		"  --keycloak-client-id emobase-tcas-client \\\n" +
		"  --keycloak-client-secret 'abc'\\''def' \\\n" +
		"  --coco-username coco \\\n" +
		"  --coco-password p@ss\n"
	if got != want {
		t.Fatalf("command =\n%s\nwant:\n%s", got, want)
	}
}

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"":                              "''",
		"abc-123_x":                     "abc-123_x",
		"https://emobase.test/keycloak": "https://emobase.test/keycloak",
		"a b":                           "'a b'",
		"a'b":                           `'a'\''b'`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSpeciesOrigin(t *testing.T) {
	cases := []struct {
		portal, slug, want string
	}{
		{"https://emobase.uni-goettingen.de", "tcas", "https://tcas.emobase.uni-goettingen.de"},
		{"https://portal.example.org/", "ptep", "https://ptep.portal.example.org"},
		{"http://localhost:9080", "tcas", "http://tcas.localhost:9080"},
	}
	for _, tc := range cases {
		if got := speciesOrigin(tc.portal, tc.slug); got != tc.want {
			t.Errorf("speciesOrigin(%q, %q) = %q, want %q", tc.portal, tc.slug, got, tc.want)
		}
	}
	if got := speciesOrigin("not-a-url", "tcas"); got != "" {
		t.Fatalf("invalid portal URL = %q", got)
	}
}

func TestValidKeycloakName(t *testing.T) {
	for _, ok := range []string{"emobase-tcas", "a.b_c-d", "A1"} {
		if !validKeycloakName(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "with space", "with/slash", "with:colon"} {
		if validKeycloakName(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestUserLabel(t *testing.T) {
	cases := []struct {
		existed, reset bool
		want           string
	}{
		{false, true, "created"},
		{true, true, "exists, password reset"},
		{true, false, "exists, password unchanged"},
	}
	for _, tc := range cases {
		if got := userLabel(tc.existed, tc.reset); got != tc.want {
			t.Errorf("userLabel(%v, %v) = %q, want %q", tc.existed, tc.reset, got, tc.want)
		}
	}
	if got := existsLabel(true, "created"); got != "already exists" {
		t.Errorf("existsLabel(true) = %q", got)
	}
	if got := existsLabel(false, "created"); got != "created" {
		t.Errorf("existsLabel(false) = %q", got)
	}
}

func TestRandomToken(t *testing.T) {
	a, err := randomToken(24)
	if err != nil {
		t.Fatal(err)
	}
	b, err := randomToken(24)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 24 || len(b) != 24 {
		t.Fatalf("lengths = %d, %d", len(a), len(b))
	}
	if a == b {
		t.Fatal("two tokens are equal")
	}
}
