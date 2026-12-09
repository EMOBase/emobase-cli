package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-cli/internal/scaffold"
	"github.com/EMOBase/emobase-cli/internal/state"
	"github.com/EMOBase/emobase-cli/internal/workspace"
)

func TestApplyDirectusUpdateSkipsMatchingFingerprint(t *testing.T) {
	root := t.TempDir()
	speciesDir := filepath.Join(root, "Tcas")
	writeDirectusFixture(t, filepath.Join(speciesDir, "directus", "schema.yaml"), "schema: v1\n")

	hash, err := directusConfigHash(speciesDir)
	if err != nil {
		t.Fatal(err)
	}

	ledger := &state.File{
		Version: state.Version,
		Stacks: map[string]*state.Stack{
			"species:Tcas": {DirectusConfigHash: hash},
		},
	}
	if err := ledger.Save(root); err != nil {
		t.Fatal(err)
	}

	ws := &workspace.Workspace{Root: root}
	st := &workspace.Stack{Role: workspace.RoleSpecies, Name: "Tcas", Dir: speciesDir}

	var out bytes.Buffer
	runner := &scaffold.Runner{DryRun: true, Stdout: &out, Stderr: &out}
	if err := applyDirectusUpdate(ws, st, runner, &out); err != nil {
		t.Fatal(err)
	}

	output := out.String()
	if !strings.Contains(output, "Directus configuration unchanged") {
		t.Fatalf("expected skip message, got %q", output)
	}
	if strings.Contains(output, "setup-directus") {
		t.Fatalf("expected no setup-directus command, got %q", output)
	}
}

func TestApplyDirectusUpdateRunsWhenFingerprintChanges(t *testing.T) {
	root := t.TempDir()
	speciesDir := filepath.Join(root, "Tcas")
	writeDirectusFixture(t, filepath.Join(speciesDir, "directus", "schema.yaml"), "schema: v1\n")

	ws := &workspace.Workspace{Root: root}
	st := &workspace.Stack{Role: workspace.RoleSpecies, Name: "Tcas", Dir: speciesDir}

	var out bytes.Buffer
	runner := &scaffold.Runner{DryRun: true, Stdout: &out, Stderr: &out}
	if err := applyDirectusUpdate(ws, st, runner, &out); err != nil {
		t.Fatal(err)
	}

	output := out.String()
	if !strings.Contains(output, "setup-directus") {
		t.Fatalf("expected setup-directus command, got %q", output)
	}
	if !strings.Contains(output, "--force-recreate directus") {
		t.Fatalf("expected directus recreate command, got %q", output)
	}
}
