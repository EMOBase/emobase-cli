package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func writeDirectusFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDirectusConfigHashTracksSchemaScriptsAndExtensions(t *testing.T) {
	dir := t.TempDir()
	schema := filepath.Join(dir, "directus", "schema.yaml")
	script := filepath.Join(dir, "directus", "scripts", "bootstrap.js")
	extension := filepath.Join(dir, "directus", "extensions", "logo", "dist", "index.js")

	writeDirectusFixture(t, schema, "schema: v1\n")
	writeDirectusFixture(t, script, "console.log('bootstrap')\n")
	writeDirectusFixture(t, extension, "export default {}\n")

	hash1, err := directusConfigHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 == "" {
		t.Fatal("expected a non-empty hash")
	}

	hash2, err := directusConfigHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 != hash2 {
		t.Fatal("hash changed without any file changes")
	}

	writeDirectusFixture(t, schema, "schema: v2\n")
	hash3, err := directusConfigHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hash3 == hash1 {
		t.Fatal("hash did not change after schema update")
	}

	writeDirectusFixture(t, script, "console.log('bootstrap v2')\n")
	hash4, err := directusConfigHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hash4 == hash3 {
		t.Fatal("hash did not change after bootstrap update")
	}

	writeDirectusFixture(t, extension, "export default { v: 2 }\n")
	hash5, err := directusConfigHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hash5 == hash4 {
		t.Fatal("hash did not change after extension update")
	}

	writeDirectusFixture(t, filepath.Join(dir, "directus", "extensions", "logo", "node_modules", "ignored.js"), "ignored\n")
	hash6, err := directusConfigHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if hash6 != hash5 {
		t.Fatal("node_modules should be ignored")
	}
}

func TestDirectusConfigHashMissingConfig(t *testing.T) {
	hash, err := directusConfigHash(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if hash != "" {
		t.Fatalf("expected empty hash, got %q", hash)
	}
}
