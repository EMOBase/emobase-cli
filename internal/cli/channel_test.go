package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-cli/internal/checks"
	"github.com/EMOBase/emobase-cli/internal/live"
	"github.com/EMOBase/emobase-cli/internal/state"
	"github.com/EMOBase/emobase-cli/internal/workspace"
)

func TestDeploymentLabels(t *testing.T) {
	cases := map[string]string{
		channelMain: "production (main)",
		channelDev:  "development (dev)",
		"":          "mixed (stacks are on different branches)",
	}
	for channel, want := range cases {
		if got := setupLabel(channel); got != want {
			t.Errorf("setupLabel(%q) = %q, want %q", channel, got, want)
		}
	}
}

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

func TestChannelInferenceFromBranches(t *testing.T) {
	root, ws := imageFixture(t)
	portalDir := filepath.Join(root, "emobase-portal-deploy")
	tcasDir := filepath.Join(root, "emobase-deploy-tcas")
	dmelDir := filepath.Join(root, "emobase-deploy-dmel")

	if ch, ok := resolveChannel(ws); !ok || ch != channelMain {
		t.Fatalf("all main resolve = %q, %v; want main, true", ch, ok)
	}

	checkoutBranch(t, tcasDir, "dev")
	ws, err := workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if ch, ok := resolveChannel(ws); ok {
		t.Fatalf("mixed species branches should be inconsistent, got %q", ch)
	}

	checkoutBranch(t, dmelDir, "dev")
	ws, err = workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if ch, ok := resolveChannel(ws); !ok || ch != channelDev {
		t.Fatalf("all species dev resolve = %q, %v; want dev, true", ch, ok)
	}

	cmd := exec.Command("git", "-C", portalDir, "checkout", "-q", "-b", "feat/test")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git checkout -b: %v\n%s", err, out)
	}
	ws, err = workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if ch, ok := resolveChannel(ws); ok {
		t.Fatalf("feature branch on portal should be inconsistent, got %q", ch)
	}
}

func TestPortalOnlyDefaultsToMain(t *testing.T) {
	root := t.TempDir()
	mkCLIStack(t, root, "emobase-portal-deploy", imagePortalCompose, "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:main\n")
	initGitCheckout(t, filepath.Join(root, "emobase-portal-deploy"), "main")
	ws, err := workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if ch, ok := resolveChannel(ws); !ok || ch != channelMain {
		t.Fatalf("portal-only resolve = %q, %v; want main, true", ch, ok)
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
}

func TestChannelInconsistencyIsSingleFinding(t *testing.T) {
	root, ws := imageFixture(t)
	checkoutBranch(t, filepath.Join(root, "emobase-deploy-tcas"), "dev")
	ws, err := workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	rep := &checks.Report{}
	addChannelFindings(ws, rep)
	if len(rep.Findings) != 1 {
		t.Fatalf("findings = %+v, want one channel.stacks warning", rep.Findings)
	}
	f := rep.Findings[0]
	if f.Check != "channel.stacks" || f.Severity != checks.Warn {
		t.Fatalf("finding = %+v", f)
	}
	if !strings.Contains(f.Message, "emobase-deploy-tcas on dev") || !strings.Contains(f.Hint, "emobase switch main") || !strings.Contains(f.Hint, "emobase switch dev") {
		t.Fatalf("finding = %+v", f)
	}
}

func TestChannelFindingsReportImageDriftOnDev(t *testing.T) {
	root, ws := imageFixture(t)
	checkoutBranch(t, filepath.Join(root, "emobase-deploy-tcas"), "dev")
	checkoutBranch(t, filepath.Join(root, "emobase-deploy-dmel"), "dev")
	ws, err := workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	rep := &checks.Report{}
	addChannelFindings(ws, rep)
	foundGenomics := false
	for _, f := range rep.Findings {
		if f.Check == "channel.stacks" {
			t.Fatalf("dev stacks should be consistent: %+v", f)
		}
		if strings.Contains(f.Message, "genomics") && f.Scope == "portal" {
			foundGenomics = true
		}
		if strings.Contains(f.Message, "annotation") || strings.Contains(f.Message, "portal-web") {
			t.Fatalf("main-only image should not drift on dev: %+v", f)
		}
		if strings.Contains(f.Message, "ontologyservice") {
			t.Fatalf("pinned image should not be checked: %+v", f)
		}
	}
	if !foundGenomics {
		t.Fatalf("no genomics drift finding in %+v", rep.Findings)
	}
}

func TestChannelFindingHasSafeFix(t *testing.T) {
	root, ws := imageFixture(t)
	rep := &checks.Report{}
	addChannelFindings(ws, rep)
	var target *checks.Finding
	for i := range rep.Findings {
		f := &rep.Findings[i]
		if f.Check == "channel.image" && f.Scope == "species:emobase-deploy-tcas" && strings.Contains(f.Message, "species-web") {
			target = f
		}
	}
	if target == nil {
		t.Fatalf("no tcas species-web finding in %+v", rep.Findings)
	}
	if !target.CanApply(false) {
		t.Fatalf("finding is not a safe fix: %+v", target)
	}
	if _, err := target.Apply(); err != nil {
		t.Fatalf("apply: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "EMOBASE_WEB_IMAGE=ghcr.io/emobase/emobase-web:main\n") {
		t.Fatalf(".env not fixed:\n%s", data)
	}
}

func TestSwitchCommandAlignsBranchesAndImages(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "switch", "dev")
	if err != nil {
		t.Fatalf("switch dev: %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "Setup: development (dev) is active") {
		t.Fatalf("output missing channel summary:\n%s", out)
	}
	if !strings.Contains(out, "Apply the switch with: emobase update --no-git") {
		t.Fatalf("output missing update hint:\n%s", out)
	}
	if strings.Contains(out, "Restart the affected stacks") {
		t.Fatalf("switch should not suggest the image-only restart hint:\n%s", out)
	}
	for _, name := range []string{"emobase-deploy-tcas", "emobase-deploy-dmel"} {
		if got := gitBranch(filepath.Join(root, name)); got != "dev" {
			t.Fatalf("%s branch = %q, want dev", name, got)
		}
	}
	if got := gitBranch(filepath.Join(root, "emobase-portal-deploy")); got != "main" {
		t.Fatalf("portal branch = %q, want main", got)
	}
	portal, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(portal), "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:dev\n") {
		t.Fatalf("portal genomics image was not updated:\n%s", portal)
	}
	if strings.Contains(string(portal), "emobase-portal-web:dev") {
		t.Fatalf("portal-web has no dev build and should stay on main:\n%s", portal)
	}
	tcas, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tcas), "EMOBASE_WEB_IMAGE=ghcr.io/emobase/emobase-web:dev\n") {
		t.Fatalf("tcas .env was not updated:\n%s", tcas)
	}
	if _, err := os.Stat(state.Path(root)); !os.IsNotExist(err) {
		t.Fatalf("switch should not write channel state: %v", err)
	}

	out, errb, err = runImageCLI(t, "--workspace", root, "switch", "main")
	if err != nil {
		t.Fatalf("switch main: %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "Setup: production (main) is active") {
		t.Fatalf("output missing channel summary:\n%s", out)
	}
	if got := gitBranch(filepath.Join(root, "emobase-deploy-tcas")); got != "main" {
		t.Fatalf("tcas branch = %q, want main", got)
	}
	portal, _ = os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if !strings.Contains(string(portal), "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:main\n") {
		t.Fatalf("portal .env not restored to main:\n%s", portal)
	}
}

func TestSwitchAllowsUntrackedBackups(t *testing.T) {
	root, _ := imageFixture(t)
	backup := filepath.Join(root, "emobase-portal-deploy", "database-backup.sql")
	if err := os.WriteFile(backup, []byte("backup data\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errb, err := runImageCLI(t, "--workspace", root, "switch", "dev"); err != nil {
		t.Fatalf("switch dev: %v, stderr = %s", err, errb)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("untracked backup was removed or moved: %v", err)
	}
	if got := gitBranch(filepath.Join(root, "emobase-deploy-tcas")); got != "dev" {
		t.Fatalf("tcas branch = %q, want dev", got)
	}
}

func TestSwitchRefusesTrackedChanges(t *testing.T) {
	root, _ := imageFixture(t)
	path := filepath.Join(root, "emobase-portal-deploy", "compose.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, []byte("\n# local edit\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = runImageCLI(t, "--workspace", root, "switch", "dev")
	if err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("err = %v, want tracked-changes refusal", err)
	}
	if got := gitBranch(filepath.Join(root, "emobase-deploy-tcas")); got != "main" {
		t.Fatalf("tcas branch = %q, want main", got)
	}
}

func TestSwitchDryRunDoesNotWrite(t *testing.T) {
	root, _ := imageFixture(t)
	before, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	out, errb, err := runImageCLI(t, "--workspace", root, "switch", "dev", "--dry-run")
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
	if got := gitBranch(filepath.Join(root, "emobase-deploy-tcas")); got != "main" {
		t.Fatalf("branch changed during dry-run: %q", got)
	}
}

func TestSwitchRejectsUnknownChannel(t *testing.T) {
	root, _ := imageFixture(t)
	if _, _, err := runImageCLI(t, "--workspace", root, "switch", "prod"); err == nil || !strings.Contains(err.Error(), "unknown setup") {
		t.Fatalf("err = %v", err)
	}
}

func TestImageSetWarnsOnChannelMismatch(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "image", "set", "genomics", "ghcr.io/emobase/emobase-genomics:dev")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "does not match the production setup") || !strings.Contains(out, "Warnings") {
		t.Fatalf("expected a channel warning:\n%s", out)
	}
}

func TestImageResetUsesResolvedDevChannel(t *testing.T) {
	root, _ := imageFixture(t)
	checkoutBranch(t, filepath.Join(root, "emobase-deploy-tcas"), "dev")
	checkoutBranch(t, filepath.Join(root, "emobase-deploy-dmel"), "dev")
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

func TestImageResetRefusesWhenStacksInconsistent(t *testing.T) {
	root, _ := imageFixture(t)
	checkoutBranch(t, filepath.Join(root, "emobase-deploy-tcas"), "dev")
	_, _, err := runImageCLI(t, "--workspace", root, "image", "reset", "genomics")
	if err == nil || !strings.Contains(err.Error(), "not on a consistent setup") {
		t.Fatalf("err = %v", err)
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
	if web == nil || web.Setup != "production" || web.Sync != "drift" || web.Policy != string(imagePolicyChannel) {
		t.Fatalf("web row = %#v", web)
	}
	ontology := findImageRow(rows, "emobase-deploy-tcas", "ONTOLOGYSERVICE_IMAGE")
	if ontology == nil || ontology.Sync != "pinned" {
		t.Fatalf("ontology row = %#v", ontology)
	}

	checkoutBranch(t, filepath.Join(root, "emobase-deploy-tcas"), "dev")
	out, errb, err = runImageCLI(t, "--workspace", root, "--json", "image", "list")
	if err != nil {
		t.Fatalf("mixed list: %v, stderr = %s", err, errb)
	}
	rows = nil
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if web := findImageRow(rows, "emobase-deploy-tcas", "EMOBASE_WEB_IMAGE"); web == nil || web.Setup != "mixed" {
		t.Fatalf("mixed web row = %#v", web)
	}
}

func TestLiveChannelFindingsCatchLocalImages(t *testing.T) {
	_, ws := imageFixture(t)
	tcas := ws.FindSpecies("Tcas")
	portal := ws.Portal

	findings := liveChannelFindings(tcas, channelMain, []live.Container{
		{Service: "fe", Image: "emobase-web:local"},
		{Service: "annotation", Image: "ghcr.io/emobase/emobase-annotation:main"},
	})
	if len(findings) != 1 || !strings.Contains(findings[0].Message, "emobase-web:local") || !strings.Contains(findings[0].Message, "emobase-web:main") {
		t.Fatalf("species findings = %+v", findings)
	}
	if !strings.Contains(findings[0].Hint, "emobase update --no-git --only") {
		t.Fatalf("hint = %q", findings[0].Hint)
	}

	portalFindings := liveChannelFindings(portal, channelMain, []live.Container{
		{Service: "fe", Image: "emobase-portal-web:local"},
		{Service: "genomicsservice", Image: "emobase-genomics:local"},
		{Service: "genomicsworker-1", Image: "emobase-genomics:local"},
	})
	if len(portalFindings) != 2 {
		t.Fatalf("portal findings = %+v, want one per distinct image", portalFindings)
	}
}

func TestLiveChannelFindingsDevMappingAndLocalOverlay(t *testing.T) {
	_, ws := imageFixture(t)
	tcas := ws.FindSpecies("Tcas")
	findings := liveChannelFindings(tcas, channelDev, []live.Container{
		{Service: "fe", Image: "ghcr.io/emobase/emobase-web:dev"},
		{Service: "annotation", Image: "ghcr.io/emobase/emobase-annotation:main"},
	})
	if len(findings) != 0 {
		t.Fatalf("dev synced findings = %+v", findings)
	}
	findings = liveChannelFindings(tcas, channelDev, []live.Container{
		{Service: "annotation", Image: "ghcr.io/emobase/emobase-annotation:dev"},
	})
	if len(findings) != 1 {
		t.Fatalf("annotation dev should be drift on dev: %+v", findings)
	}

	tcas.Env.Set("COMPOSE_FILE", "compose.yml:compose.local.yml")
	findings = liveChannelFindings(tcas, channelMain, []live.Container{
		{Service: "fe", Image: "emobase-web:local"},
	})
	if len(findings) != 0 {
		t.Fatalf("local overlay should be ignored: %+v", findings)
	}
}

func TestChannelWarningsForSelectedStacks(t *testing.T) {
	root, ws := imageFixture(t)
	warnings := channelWarnings(ws, []*workspace.Stack{ws.Portal})
	if len(warnings) == 0 || !strings.Contains(warnings[0], "genomics") {
		t.Fatalf("warnings = %#v", warnings)
	}
	warnings = channelWarnings(ws, ws.Species)
	if len(warnings) == 0 || !strings.Contains(warnings[0], "species-web") {
		t.Fatalf("species warnings = %#v", warnings)
	}
	checkoutBranch(t, filepath.Join(root, "emobase-deploy-tcas"), "dev")
	ws, err := workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	warnings = channelWarnings(ws, ws.All())
	if len(warnings) != 1 || !strings.Contains(warnings[0], "consistent setup") {
		t.Fatalf("inconsistent warnings = %#v", warnings)
	}
}
