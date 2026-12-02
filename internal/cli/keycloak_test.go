package cli

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestKeycloakCommandsHavePrintCreate(t *testing.T) {
	a := &App{}
	for _, cmd := range []*cobra.Command{a.keycloakRealmCreateCmd(), a.keycloakConfigSpeciesCmd()} {
		if cmd.Flags().Lookup("print-create") == nil {
			t.Errorf("%s has no --print-create flag", cmd.Name())
		}
	}
}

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
	if got := foundLabel(true); got != "already exists" {
		t.Errorf("foundLabel(true) = %q", got)
	}
	if got := foundLabel(false); got != "missing; will be created" {
		t.Errorf("foundLabel(false) = %q", got)
	}
	if got := realmLabel(true); got != "already exists, skipped" {
		t.Errorf("realmLabel(true) = %q", got)
	}
	if got := realmLabel(false); got != "created" {
		t.Errorf("realmLabel(false) = %q", got)
	}
	if got := clientLabel(false, false); got != "created" {
		t.Errorf("clientLabel(false) = %q", got)
	}
	if got := clientLabel(true, false); got != "already exists, secret kept" {
		t.Errorf("clientLabel(true, false) = %q", got)
	}
	if got := clientLabel(true, true); got != "already exists, secret rotated" {
		t.Errorf("clientLabel(true, true) = %q", got)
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
