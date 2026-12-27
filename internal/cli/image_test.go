package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-cli/internal/workspace"
)

const (
	imagePortalCompose = `services:
  genomicsservice:
    image: ${EMOBASE_GENOMICS_IMAGE:-ghcr.io/emobase/emobase-genomics:main}
  fe:
    image: ${EMOBASE_PORTAL_WEB_IMAGE:-ghcr.io/emobase/emobase-portal-web:main}
`
	imageSpeciesCompose = `services:
  directus:
    image: directus/directus:11
  fe:
    image: ${EMOBASE_WEB_IMAGE:-ghcr.io/emobase/emobase-web:dev}
  ontologyservice:
    image: ${ONTOLOGYSERVICE_IMAGE:-ghcr.io/emobase/ibb-ontologyservice:v1.6.2}
  annotation:
    image: ${ANNOTATION_IMAGE:-ghcr.io/emobase/emobase-annotation:main}
`
	imageTcasOverlay = `services:
  oba:
    image: ${OBA_IMAGE:-openjdk:7}
`
)

func initGitCheckout(t *testing.T, dir, branch string, extraBranches ...string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".env\n.env.bak\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", branch)
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	run("add", "-A")
	run("commit", "-qm", "init")
	for _, extra := range extraBranches {
		run("branch", extra)
	}
}

func checkoutBranch(t *testing.T, dir, branch string) {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "checkout", "-q", branch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git checkout %s: %v\n%s", branch, err, out)
	}
}

func imageFixture(t *testing.T) (string, *workspace.Workspace) {
	t.Helper()
	root := t.TempDir()
	mkCLIStack(t, root, "emobase-portal-deploy", imagePortalCompose,
		"# portal\nEMOBASE_GENOMICS_IMAGE=emobase-genomics:local\nEMOBASE_PORTAL_WEB_IMAGE=\n")
	mkCLIStack(t, root, "emobase-deploy-tcas", imageSpeciesCompose,
		"MAIN_SPECIES=Tcas\nCOMPOSE_FILE=compose.yml:compose.tcas.yml\n# tcas\nEMOBASE_WEB_IMAGE=ghcr.io/emobase/emobase-web:test\n")
	if err := os.WriteFile(filepath.Join(root, "emobase-deploy-tcas", "compose.tcas.yml"), []byte(imageTcasOverlay), 0o600); err != nil {
		t.Fatal(err)
	}
	mkCLIStack(t, root, "emobase-deploy-dmel", imageSpeciesCompose, "MAIN_SPECIES=Dmel\n")
	initGitCheckout(t, filepath.Join(root, "emobase-portal-deploy"), "main")
	initGitCheckout(t, filepath.Join(root, "emobase-deploy-tcas"), "main", "dev")
	initGitCheckout(t, filepath.Join(root, "emobase-deploy-dmel"), "main", "dev")
	ws, err := workspace.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, ws
}

func findImageRow(rows []imageRow, checkout, variable string) *imageRow {
	for i := range rows {
		if rows[i].Checkout == checkout && rows[i].Variable == variable {
			return &rows[i]
		}
	}
	return nil
}

func runImageCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := New()
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errb.String(), err
}

func TestImageRowsUseEnvOrDefault(t *testing.T) {
	_, ws := imageFixture(t)
	rows := imageRows(ws, false)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4: %#v", len(rows), rows)
	}

	genomics := findImageRow(rows, "emobase-portal-deploy", "EMOBASE_GENOMICS_IMAGE")
	if genomics == nil || genomics.Image != "emobase-genomics:local" || genomics.Source != imageSourceEnv {
		t.Fatalf("genomics row = %#v", genomics)
	}
	if genomics.Default != "ghcr.io/emobase/emobase-genomics:main" {
		t.Fatalf("genomics default = %q", genomics.Default)
	}

	portalWeb := findImageRow(rows, "emobase-portal-deploy", "EMOBASE_PORTAL_WEB_IMAGE")
	if portalWeb == nil || portalWeb.Image != "ghcr.io/emobase/emobase-portal-web:main" || portalWeb.Source != imageSourceDefault {
		t.Fatalf("portal-web row = %#v", portalWeb)
	}

	dmel := findImageRow(rows, "emobase-deploy-dmel", "EMOBASE_WEB_IMAGE")
	if dmel == nil || dmel.Image != "ghcr.io/emobase/emobase-web:dev" || dmel.Source != imageSourceDefault {
		t.Fatalf("dmel row = %#v", dmel)
	}
	tcas := findImageRow(rows, "emobase-deploy-tcas", "EMOBASE_WEB_IMAGE")
	if tcas == nil || tcas.Image != "ghcr.io/emobase/emobase-web:test" || tcas.Source != imageSourceEnv {
		t.Fatalf("tcas row = %#v", tcas)
	}
}

func TestImageListJSON(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "--json", "image", "list")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	var rows []imageRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}
	if row := findImageRow(rows, "emobase-portal-deploy", "EMOBASE_GENOMICS_IMAGE"); row == nil || row.Image != "emobase-genomics:local" {
		t.Fatalf("genomics row = %#v", row)
	}
}

func TestImageListAllJSONIncludesServices(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "--json", "image", "list", "--all")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	var rows []imageRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(rows) != 9 {
		t.Fatalf("rows = %d, want 9", len(rows))
	}
	if row := findImageRow(rows, "emobase-deploy-tcas", "ONTOLOGYSERVICE_IMAGE"); row == nil || row.Image != "ghcr.io/emobase/ibb-ontologyservice:v1.6.2" {
		t.Fatalf("ontology row = %#v", row)
	}
	if row := findImageRow(rows, "emobase-deploy-tcas", "ANNOTATION_IMAGE"); row == nil || row.Image != "ghcr.io/emobase/emobase-annotation:main" || row.Default != "ghcr.io/emobase/emobase-annotation:main" {
		t.Fatalf("annotation row = %#v", row)
	}
	if row := findImageRow(rows, "emobase-deploy-tcas", "OBA_IMAGE"); row == nil || row.Image != "openjdk:7" {
		t.Fatalf("oba row = %#v", row)
	}
}

func TestImageListTextShowsDefaults(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "image")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	for _, want := range []string{
		"Container images",
		"default (yes/no/-): yes = matches Compose fallback; no = .env override; - = no Compose fallback",
		"emobase-genomics:local",
		"ghcr.io/emobase/emobase-portal-web:main",
		"emobase image set",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestImageListShowsDefaultFlag(t *testing.T) {
	out := renderImages([]imageRow{
		{
			Target: "species-web", Checkout: "Tcas", Variable: "EMOBASE_WEB_IMAGE",
			Image: "ghcr.io/emobase/emobase-web:dev", Source: imageSourceEnv,
			Default: "ghcr.io/emobase/emobase-web:dev", Role: "species",
		},
		{
			Target: "genomics", Checkout: "portal", Variable: "EMOBASE_GENOMICS_IMAGE",
			Image: "emobase-genomics:local", Source: imageSourceEnv,
			Default: "ghcr.io/emobase/emobase-genomics:dev", Role: "portal",
		},
		{
			Target: "no-fallback", Checkout: "portal", Variable: "CUSTOM_IMAGE",
			Image: "custom:local", Source: imageSourceEnv, Role: "portal",
		},
	})
	if got := strings.Count(out, "ghcr.io/emobase/emobase-web:dev"); got != 1 {
		t.Fatalf("matching default should not be repeated, got %d occurrences:\n%s", got, out)
	}
	if line := imageTableLine(out, "species-web"); !strings.HasSuffix(strings.TrimSpace(line), "yes") {
		t.Fatalf("species-web should be marked default:\n%s", out)
	}
	if line := imageTableLine(out, "genomics"); !strings.HasSuffix(strings.TrimSpace(line), "no") {
		t.Fatalf("genomics override should not be marked default:\n%s", out)
	}
	if line := imageTableLine(out, "no-fallback"); !strings.HasSuffix(strings.TrimSpace(line), "-") {
		t.Fatalf("missing fallback should be shown with a dash:\n%s", out)
	}
}

func imageTableLine(out, target string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, target+" ") {
			return line
		}
	}
	return ""
}

func TestImageSetOnlyUpdatesSelectedSpecies(t *testing.T) {
	root, _ := imageFixture(t)
	_, errb, err := runImageCLI(t, "--workspace", root, "image", "set", "species-web", "emobase-web:local", "--only", "Tcas")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}

	tcas, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tcas), "EMOBASE_WEB_IMAGE=emobase-web:local\n") {
		t.Fatalf("tcas .env =\n%s", tcas)
	}
	dmel, err := os.ReadFile(filepath.Join(root, "emobase-deploy-dmel", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dmel), "EMOBASE_WEB_IMAGE") {
		t.Fatalf("dmel .env should be unchanged:\n%s", dmel)
	}
}

func TestImageSetPreservesCommentsAndCreatesBackup(t *testing.T) {
	root, _ := imageFixture(t)
	_, errb, err := runImageCLI(t, "--workspace", root, "image", "set", "genomics", "emobase-genomics:test")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}

	path := filepath.Join(root, "emobase-portal-deploy", ".env")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "# portal\n") {
		t.Fatalf(".env lost its comment:\n%s", data)
	}
	if !strings.Contains(string(data), "EMOBASE_GENOMICS_IMAGE=emobase-genomics:test\n") {
		t.Fatalf(".env =\n%s", data)
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bak), "EMOBASE_GENOMICS_IMAGE=emobase-genomics:local\n") {
		t.Fatalf("backup =\n%s", bak)
	}
}

func TestImageResetSetsChannelTag(t *testing.T) {
	root, _ := imageFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "image", "reset", "genomics")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "ghcr.io/emobase/emobase-genomics:main") {
		t.Errorf("output does not show the channel image:\n%s", out)
	}

	path := filepath.Join(root, "emobase-portal-deploy", ".env")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:main\n") {
		t.Fatalf("override was not reset to the channel tag:\n%s", data)
	}
	if !strings.Contains(string(data), "# portal\n") || !strings.Contains(string(data), "EMOBASE_PORTAL_WEB_IMAGE=\n") {
		t.Fatalf(".env lost other content:\n%s", data)
	}

	out, _, err = runImageCLI(t, "--workspace", root, "image", "reset", "genomics")
	if err != nil {
		t.Fatalf("second reset: %v", err)
	}
	if !strings.Contains(out, "No image changes for genomics.") {
		t.Fatalf("second reset output:\n%s", out)
	}
}

func TestImageAllIncludesServiceImagesAndTcasOverlay(t *testing.T) {
	_, ws := imageFixture(t)
	rows := imageRows(ws, true)

	ontology := findImageRow(rows, "emobase-deploy-tcas", "ONTOLOGYSERVICE_IMAGE")
	if ontology == nil || ontology.Image != "ghcr.io/emobase/ibb-ontologyservice:v1.6.2" || ontology.Source != imageSourceDefault {
		t.Fatalf("ontology row = %#v", ontology)
	}
	if row := findImageRow(rows, "emobase-deploy-dmel", "ONTOLOGYSERVICE_IMAGE"); row == nil {
		t.Fatal("service images should be listed for every species")
	}
	oba := findImageRow(rows, "emobase-deploy-tcas", "OBA_IMAGE")
	if oba == nil || oba.Image != "openjdk:7" || oba.Source != imageSourceDefault {
		t.Fatalf("oba row = %#v", oba)
	}
	if row := findImageRow(rows, "emobase-deploy-dmel", "OBA_IMAGE"); row != nil {
		t.Fatalf("dmel has no Tcas overlay but an OBA row: %#v", row)
	}
}

func TestImageAllIncludesAnnotationService(t *testing.T) {
	_, ws := imageFixture(t)
	rows := imageRows(ws, true)

	for _, checkout := range []string{"emobase-deploy-tcas", "emobase-deploy-dmel"} {
		row := findImageRow(rows, checkout, "ANNOTATION_IMAGE")
		if row == nil || row.Image != "ghcr.io/emobase/emobase-annotation:main" || row.Source != imageSourceDefault {
			t.Fatalf("annotation row for %s = %#v", checkout, row)
		}
	}
}

func TestImageDefaultListHidesUnchangedServicesButShowsOverrides(t *testing.T) {
	root, _ := imageFixture(t)
	out, _, err := runImageCLI(t, "--workspace", root, "image")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "ONTOLOGYSERVICE_IMAGE") {
		t.Fatalf("default list should hide unchanged service images:\n%s", out)
	}

	_, errb, err := runImageCLI(t, "--workspace", root, "image", "set", "ontology", "ghcr.io/emobase/ibb-ontologyservice:test", "--only", "Tcas")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	out, _, err = runImageCLI(t, "--workspace", root, "image")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "ONTOLOGYSERVICE_IMAGE") || !strings.Contains(out, "ghcr.io/emobase/ibb-ontologyservice:test") {
		t.Fatalf("default list should show an explicit service override:\n%s", out)
	}
}

func TestImageSetServiceTargetOnlyUpdatesSelectedSpecies(t *testing.T) {
	root, _ := imageFixture(t)
	_, errb, err := runImageCLI(t, "--workspace", root, "image", "set", "ontologyservice", "ghcr.io/emobase/ibb-ontologyservice:test", "--only", "Tcas")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	tcas, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tcas), "ONTOLOGYSERVICE_IMAGE=ghcr.io/emobase/ibb-ontologyservice:test\n") {
		t.Fatalf("tcas .env =\n%s", tcas)
	}
	dmel, err := os.ReadFile(filepath.Join(root, "emobase-deploy-dmel", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dmel), "ONTOLOGYSERVICE_IMAGE") {
		t.Fatalf("dmel .env should be unchanged:\n%s", dmel)
	}
}

func TestImageResetServiceTarget(t *testing.T) {
	root, _ := imageFixture(t)
	if _, _, err := runImageCLI(t, "--workspace", root, "image", "set", "ontology", "ghcr.io/emobase/ibb-ontologyservice:test", "--only", "Tcas"); err != nil {
		t.Fatal(err)
	}
	out, errb, err := runImageCLI(t, "--workspace", root, "image", "reset", "ontology", "--only", "Tcas")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "(default: ghcr.io/emobase/ibb-ontologyservice:v1.6.2)") {
		t.Fatalf("output does not show the service default:\n%s", out)
	}
	tcas, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(tcas), "ONTOLOGYSERVICE_IMAGE") {
		t.Fatalf("override was not removed:\n%s", tcas)
	}
}

func TestImageResetAllRemovesEveryOverride(t *testing.T) {
	root, _ := imageFixture(t)
	for _, args := range [][]string{
		{"image", "set", "ontologyservice", "ghcr.io/emobase/ibb-ontologyservice:test", "--only", "Tcas"},
		{"image", "set", "oba", "azul/zulu-openjdk:7", "--only", "Tcas"},
	} {
		if _, errb, err := runImageCLI(t, append([]string{"--workspace", root}, args...)...); err != nil {
			t.Fatalf("setup %v: %v, stderr = %s", args, err, errb)
		}
	}

	out, errb, err := runImageCLI(t, "--workspace", root, "image", "reset", "--all")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "Restart the affected stacks to apply: emobase up --pull\n") {
		t.Fatalf("mixed portal/species reset should suggest emobase up --pull:\n%s", out)
	}

	portal, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(portal), "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:main\n") {
		t.Fatalf("portal image was not reset to the channel tag:\n%s", portal)
	}
	tcas, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tcas), "EMOBASE_WEB_IMAGE=ghcr.io/emobase/emobase-web:main\n") {
		t.Fatalf("species web image was not reset to the channel tag:\n%s", tcas)
	}
	for _, key := range []string{"ONTOLOGYSERVICE_IMAGE", "OBA_IMAGE"} {
		if strings.Contains(string(tcas), key) {
			t.Fatalf("%s was not removed:\n%s", key, tcas)
		}
	}
	if !strings.Contains(string(tcas), "MAIN_SPECIES=Tcas\n") || !strings.Contains(string(tcas), "COMPOSE_FILE=compose.yml:compose.tcas.yml\n") {
		t.Fatalf("reset lost unrelated settings:\n%s", tcas)
	}

	out, _, err = runImageCLI(t, "--workspace", root, "image", "reset", "--all")
	if err != nil {
		t.Fatalf("second reset: %v", err)
	}
	if !strings.Contains(out, "No image changes.") {
		t.Fatalf("second reset output:\n%s", out)
	}
}

func imageNoFallbackFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mkCLIStack(t, root, "emobase-portal-deploy", `services:
  genomicsservice:
    image: ${EMOBASE_GENOMICS_IMAGE}
  fe:
    image: ${EMOBASE_PORTAL_WEB_IMAGE:-ghcr.io/emobase/emobase-portal-web:main}
`, "EMOBASE_GENOMICS_IMAGE=emobase-genomics:local\nEMOBASE_PORTAL_WEB_IMAGE=ghcr.io/emobase/emobase-portal-web:main\n")
	return root
}

func imagePinnedNoFallbackFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mkCLIStack(t, root, "emobase-deploy-tcas", `services:
  directus:
    image: directus/directus:11
  ontologyservice:
    image: ${ONTOLOGYSERVICE_IMAGE}
  fe:
    image: ${EMOBASE_WEB_IMAGE}
`, "MAIN_SPECIES=Tcas\nONTOLOGYSERVICE_IMAGE=ghcr.io/emobase/ibb-ontologyservice:test\nEMOBASE_WEB_IMAGE=ghcr.io/emobase/emobase-web:test\n")
	return root
}

func TestImageResetChannelWritesExplicitWithoutComposeFallback(t *testing.T) {
	root := imageNoFallbackFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "image", "reset", "genomics")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "ghcr.io/emobase/emobase-genomics:main") {
		t.Fatalf("output does not show the channel image:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(root, "emobase-portal-deploy", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "EMOBASE_GENOMICS_IMAGE=ghcr.io/emobase/emobase-genomics:main\n") {
		t.Fatalf("channel image was not written:\n%s", data)
	}
}

func TestImageResetRefusesPinnedWithoutComposeFallback(t *testing.T) {
	root := imagePinnedNoFallbackFixture(t)
	_, _, err := runImageCLI(t, "--workspace", root, "image", "reset", "ontology")
	if err == nil || !strings.Contains(err.Error(), "no Compose fallback") {
		t.Fatalf("err = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "ONTOLOGYSERVICE_IMAGE=ghcr.io/emobase/ibb-ontologyservice:test\n") {
		t.Fatalf(".env was modified before the preflight failed:\n%s", data)
	}
}

func TestImageResetAllSkipsPinnedNoFallback(t *testing.T) {
	root := imagePinnedNoFallbackFixture(t)
	out, errb, err := runImageCLI(t, "--workspace", root, "image", "reset", "--all")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	if !strings.Contains(out, "left ontologyservice unchanged") || !strings.Contains(out, "no Compose fallback") {
		t.Fatalf("output does not explain the skipped image:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "ONTOLOGYSERVICE_IMAGE=ghcr.io/emobase/ibb-ontologyservice:test\n") {
		t.Fatalf("no-fallback pinned image should be left untouched:\n%s", data)
	}
	if !strings.Contains(string(data), "EMOBASE_WEB_IMAGE=ghcr.io/emobase/emobase-web:main\n") {
		t.Fatalf("channel image should reset to the channel tag:\n%s", data)
	}
}

func TestImageNewDisplayWithoutFallback(t *testing.T) {
	if got := imageNewDisplay(imageChange{Reset: true}); got != "(unset; no Compose fallback)" {
		t.Fatalf("imageNewDisplay = %q", got)
	}
}

func TestImageResetAllRejectsTargetAndOnly(t *testing.T) {
	root, _ := imageFixture(t)
	if _, _, err := runImageCLI(t, "--workspace", root, "image", "reset", "--all", "genomics"); err == nil || !strings.Contains(err.Error(), "cannot be used together") {
		t.Fatalf("target with --all: err = %v", err)
	}
	if _, _, err := runImageCLI(t, "--workspace", root, "image", "reset", "--all", "--only", "Tcas"); err == nil || !strings.Contains(err.Error(), "cannot be used together") {
		t.Fatalf("--only with --all: err = %v", err)
	}
}

func TestImageResetRequiresTargetOrAll(t *testing.T) {
	root, _ := imageFixture(t)
	_, _, err := runImageCLI(t, "--workspace", root, "image", "reset")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"choose an image to reset", "Targets:", "emobase image reset genomics", "emobase image reset --all"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%s", want, err)
		}
	}
}

func TestImageOBARequiresTcasOverlay(t *testing.T) {
	root, _ := imageFixture(t)
	_, errb, err := runImageCLI(t, "--workspace", root, "image", "set", "oba", "azul/zulu-openjdk:7", "--only", "Tcas")
	if err != nil {
		t.Fatalf("err = %v, stderr = %s", err, errb)
	}
	tcas, err := os.ReadFile(filepath.Join(root, "emobase-deploy-tcas", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tcas), "OBA_IMAGE=azul/zulu-openjdk:7\n") {
		t.Fatalf("tcas .env =\n%s", tcas)
	}

	_, _, err = runImageCLI(t, "--workspace", root, "image", "set", "oba", "azul/zulu-openjdk:7", "--only", "Dmel")
	if err == nil || !strings.Contains(err.Error(), "using compose.tcas.yml") {
		t.Fatalf("err = %v", err)
	}
}

func TestSpeciesWebAliases(t *testing.T) {
	for _, name := range []string{"species-web", "web", "emobase-web"} {
		target, ok := findImageTarget(name)
		if !ok || target.Name != "species-web" {
			t.Errorf("findImageTarget(%q) = %q, %v", name, target.Name, ok)
		}
	}
}

func TestAnnotationAliases(t *testing.T) {
	for _, name := range []string{"annotation", "emobase-annotation", "annotation-service"} {
		target, ok := findImageTarget(name)
		if !ok || target.Name != "annotation" || target.Variable != "ANNOTATION_IMAGE" {
			t.Errorf("findImageTarget(%q) = %#v, %v", name, target, ok)
		}
	}
}

func TestImageSetRejectsWhitespace(t *testing.T) {
	root, _ := imageFixture(t)
	_, _, err := runImageCLI(t, "--workspace", root, "image", "set", "genomics", "two words")
	if err == nil || !strings.Contains(err.Error(), "whitespace") {
		t.Fatalf("err = %v", err)
	}
}

func TestImageSetRejectsMismatchedOnly(t *testing.T) {
	root, _ := imageFixture(t)
	_, _, err := runImageCLI(t, "--workspace", root, "image", "set", "species-web", "emobase-web:local", "--only", "portal")
	if err == nil || !strings.Contains(err.Error(), "does not select a species stack") {
		t.Fatalf("err = %v", err)
	}
}

func TestUnknownImageTarget(t *testing.T) {
	root, _ := imageFixture(t)
	_, _, err := runImageCLI(t, "--workspace", root, "image", "set", "database", "x")
	if err == nil || !strings.Contains(err.Error(), "unknown image target") {
		t.Fatalf("err = %v", err)
	}
}
