package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-cli/internal/checks"
	"github.com/EMOBase/emobase-cli/internal/state"
	"github.com/EMOBase/emobase-cli/internal/workspace"
)

func TestImageTagAndRepository(t *testing.T) {
	cases := []struct {
		ref  string
		tag  string
		repo string
	}{
		{"ghcr.io/emobase/emobase-web:main", "main", "ghcr.io/emobase/emobase-web"},
		{"ghcr.io/emobase/emobase-web:dev@sha256:abc", "dev", "ghcr.io/emobase/emobase-web"},
		{"ghcr.io/emobase/emobase-web@sha256:abc", "", "ghcr.io/emobase/emobase-web"},
		{"localhost:5000/emobase/web:dev", "dev", "localhost:5000/emobase/web"},
		{"emobase-web:test", "test", "emobase-web"},
		{"emobase-web", "", "emobase-web"},
	}
	for _, tc := range cases {
		if got := imageTag(tc.ref); got != tc.tag {
			t.Errorf("imageTag(%q) = %q, want %q", tc.ref, got, tc.tag)
		}
		if got := imageRepository(tc.ref); got != tc.repo {
			t.Errorf("imageRepository(%q) = %q, want %q", tc.ref, got, tc.repo)
		}
	}
}

func setChannelState(t *testing.T, root, key, channel string) {
	t.Helper()
	f, err := state.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	f.Entry(key).Channel = channel
	if err := f.Save(root); err != nil {
		t.Fatal(err)
	}
}

func TestChannelDefaultsAndStateOverride(t *testing.T) {
	root, ws := imageFixture(t)
	if got := channelForStack(ws, ws.Portal); got != channelMain {
		t.Fatalf("default channel = %q, want main", got)
	}
	f, err := state.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	f.Channel = channelDev
	if err := f.Save(root); err != nil {
		t.Fatal(err)
	}
	ws, err = workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := channelForStack(ws, ws.Portal); got != channelDev {
		t.Fatalf("workspace channel = %q, want dev", got)
	}
	if got := channelForStack(ws, ws.Species[0]); got != channelDev {
		t.Fatalf("species workspace channel = %q, want dev", got)
	}
	setChannelState(t, root, "portal", channelMain)
	ws, err = workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := channelForStack(ws, ws.Portal); got != channelMain {
		t.Fatalf("per-stack channel = %q, want main", got)
	}
	if got := channelForStack(ws, ws.Species[0]); got != channelDev {
		t.Fatalf("other stack should keep workspace channel, got %q", got)
	}
}

func TestDevChannelImageMapping(t *testing.T) {
	cases := map[string]string{
		"genomics":    "ghcr.io/emobase/emobase-genomics:dev",
		"species-web": "ghcr.io/emobase/emobase-web:dev",
		"portal-web":  "ghcr.io/emobase/emobase-portal-web:main",
		"annotation":  "ghcr.io/emobase/emobase-annotation:main",
	}
	for name, want := range cases {
		target, ok := findImageTarget(name)
		if !ok {
			t.Fatalf("target %s not found", name)
		}
		if got := channelImage(target, channelDev); got != want {
			t.Errorf("channelImage(%s, dev) = %q, want %q", name, got, want)
		}
	}
	annotation, _ := findImageTarget("annotation")
	drift := channelDrift{
		Target: "annotation", Channel: channelDev,
		Actual:   "ghcr.io/emobase/emobase-annotation:main",
		Expected: channelImage(annotation, channelDev),
	}
	if drift.Actual != drift.Expected {
		t.Fatalf("annotation main image should match dev channel mapping: %+v", drift)
	}
}

func TestChannelFindingsReportImageDrift(t *testing.T) {
	root, ws := imageFixture(t)
	setChannelState(t, root, "portal", channelDev)
	ws, err := workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	rep := &checks.Report{}
	addChannelFindings(ws, rep)
	found := false
	for _, f := range rep.Findings {
		if f.Check != "channel.image" || f.Scope != "portal" {
			continue
		}
		if strings.Contains(f.Message, "genomics") && strings.Contains(f.Message, "channel dev") {
			found = true
		}
		if strings.Contains(f.Message, "ontologyservice") {
			t.Fatalf("pinned service should not be a channel finding: %+v", f)
		}
	}
	if !found {
		t.Fatalf("no genomics drift finding in %+v", rep.Findings)
	}
}

func TestSwitchCommandAlignsImagesAndState(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "switch", "dev", "--no-git")
	if err != nil {
		t.Fatalf("switch dev: %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "Channel dev is recorded") {
		t.Fatalf("output missing channel summary:\n%s", out)
	}
	portal, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(portal), "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:dev\n") {
		t.Fatalf("portal genomics image was not updated:\n%s", portal)
	}
	if strings.Contains(string(portal), "emobase-portal-web:dev") || !strings.Contains(string(portal), "EMOBASE_PORTAL_WEB_IMAGE=\n") {
		t.Fatalf("portal-web has no dev build and should stay on main:\n%s", portal)
	}
	tcas, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tcas), "EMOBASE_WEB_IMAGE=ghcr.io/emobase/emobase-web:dev\n") {
		t.Fatalf("tcas .env was not updated:\n%s", tcas)
	}
	ledger, err := state.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if ledger.Channel != channelDev {
		t.Fatalf("workspace channel = %q, want dev", ledger.Channel)
	}
	for _, key := range []string{"portal", "species:emobase-deploy-tcas", "species:emobase-deploy-dmel"} {
		if entry := ledger.Stacks[key]; entry == nil || entry.Channel != "" {
			t.Fatalf("%s should use the workspace channel, state = %#v", key, entry)
		}
	}

	out, errb, err = runImageCLI(t, "--workspace", root, "switch", "main", "--no-git")
	if err != nil {
		t.Fatalf("switch main: %v, stderr = %s", err, errb)
	}
	portal, _ = os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if !strings.Contains(string(portal), "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:main\n") {
		t.Fatalf("portal .env not restored to main:\n%s", portal)
	}
	if !strings.Contains(out, "Channel main is recorded") {
		t.Fatalf("output missing channel summary:\n%s", out)
	}
}

func TestSwitchOnlySetsPerStackChannel(t *testing.T) {
	root, _ := imageFixture(t)
	before, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	_, errb, err := runImageCLI(t, "--workspace", root, "switch", "dev", "--no-git", "--only", "Tcas")
	if err != nil {
		t.Fatalf("switch --only dev: %v, stderr = %s", err, errb)
	}
	after, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("portal .env changed by --only Tcas:\n%s", after)
	}
	ledger, err := state.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if validChannel(ledger.Channel) {
		t.Fatalf("workspace channel should stay unset, got %q", ledger.Channel)
	}
	if entry := ledger.Stacks["species:emobase-deploy-tcas"]; entry == nil || entry.Channel != channelDev {
		t.Fatalf("tcas state = %#v", entry)
	}
	if entry := ledger.Stacks["portal"]; entry != nil && entry.Channel != "" {
		t.Fatalf("portal should not be overridden: %#v", entry)
	}
}

func TestSwitchDryRunDoesNotWrite(t *testing.T) {
	root, _ := imageFixture(t)
	before, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	out, errb, err := runImageCLI(t, "--workspace", root, "switch", "dev", "--no-git", "--dry-run")
	if err != nil {
		t.Fatalf("switch dry-run: %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "Dry run") || !strings.Contains(out, "ghcr.io/emobase/emobase-genomics:dev") {
		t.Fatalf("dry-run output:\n%s", out)
	}
	after, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf(".env changed during dry-run:\n%s", after)
	}
	if _, err := os.Stat(state.Path(root)); !os.IsNotExist(err) {
		t.Fatalf("state file was written during dry-run: %v", err)
	}
}

func TestSwitchRejectsUnknownChannel(t *testing.T) {
	root, _ := imageFixture(t)
	if _, _, err := runImageCLI(t, "--workspace", root, "switch", "prod", "--no-git"); err == nil || !strings.Contains(err.Error(), "unknown channel") {
		t.Fatalf("err = %v", err)
	}
}

func TestImageSetWarnsOnChannelMismatch(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "image", "set", "genomics", "ghcr.io/emobase/emobase-genomics:dev")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "does not match channel main") || !strings.Contains(out, "Warnings") {
		t.Fatalf("expected a channel warning:\n%s", out)
	}
}

func TestImageResetUsesStateChannel(t *testing.T) {
	root, _ := imageFixture(t)
	setChannelState(t, root, "portal", channelDev)
	out, errb, err := runImageCLI(t, "--workspace", root, "image", "reset", "genomics")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "ghcr.io/emobase/emobase-genomics:dev") {
		t.Fatalf("reset did not use dev channel:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:dev\n") {
		t.Fatalf("portal .env =\n%s", data)
	}
}

func TestImageListShowsChannelAndSync(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "--json", "image", "list", "--all")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	var rows []imageRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	web := findImageRow(rows, "emobase-deploy-tcas", "EMOBASE_WEB_IMAGE")
	if web == nil || web.Channel != channelMain || web.Sync != "drift" || web.Policy != string(imagePolicyChannel) {
		t.Fatalf("web row = %#v", web)
	}
	ontology := findImageRow(rows, "emobase-deploy-tcas", "ONTOLOGYSERVICE_IMAGE")
	if ontology == nil || ontology.Sync != "pinned" {
		t.Fatalf("ontology row = %#v", ontology)
	}
}

func TestDevChannelDoesNotWarnForMainOnlyImages(t *testing.T) {
	root, ws := imageFixture(t)
	f, err := state.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	f.Channel = channelDev
	if err := f.Save(root); err != nil {
		t.Fatal(err)
	}
	ws, err = workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	rep := &checks.Report{}
	addChannelFindings(ws, rep)
	for _, f := range rep.Findings {
		if strings.Contains(f.Message, "annotation") {
			t.Fatalf("annotation main image should not warn on dev channel: %+v", f)
		}
	}
}

func TestChannelWarningsForSelectedStacks(t *testing.T) {
	root, ws := imageFixture(t)
	setChannelState(t, root, "portal", channelDev)
	ws, err := workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	warnings := channelWarnings(ws, []*workspace.Stack{ws.Portal})
	if len(warnings) == 0 || !strings.Contains(warnings[0], "genomics") {
		t.Fatalf("warnings = %#v", warnings)
	}
	if got := channelWarnings(ws, ws.Species); len(got) == 0 || !strings.Contains(got[0], "species-web") {
		t.Fatalf("species warnings = %#v", got)
	}
}
