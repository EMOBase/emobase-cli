package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/EMOBase/emobase-cli/internal/scaffold"
	"github.com/EMOBase/emobase-cli/internal/state"
	"github.com/EMOBase/emobase-cli/internal/workspace"
)

// directusConfigHash fingerprints the Directus configuration shipped by a
// species checkout. Schema, bootstrap permissions and the custom extension all
// require running setup-directus; unrelated web-only updates must not.
func directusConfigHash(dir string) (string, error) {
	h := sha256.New()
	found := false

	roots := []string{
		filepath.Join(dir, "directus", "schema.yaml"),
		filepath.Join(dir, "directus", "scripts"),
		filepath.Join(dir, "directus", "extensions"),
	}

	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		found = true

		if !info.IsDir() {
			if err := hashDirectusFile(h, dir, root); err != nil {
				return "", err
			}
			continue
		}

		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "node_modules" || entry.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if entry.Name() == ".DS_Store" {
				return nil
			}
			return hashDirectusFile(h, dir, path)
		})
		if err != nil {
			return "", err
		}
	}

	if !found {
		return "", nil
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashDirectusFile(h hash.Hash, root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}

	if _, err := fmt.Fprintf(h, "%s\x00", filepath.ToSlash(rel)); err != nil {
		return err
	}

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	if _, err := io.Copy(h, file); err != nil {
		return err
	}
	_, err = h.Write([]byte{0})
	return err
}

// applyDirectusUpdate runs setup-directus only when the schema, bootstrap or
// extension changed. The applied hash is recorded in the workspace ledger.
func applyDirectusUpdate(ws *workspace.Workspace, st *workspace.Stack, r *scaffold.Runner, out io.Writer) error {
	hash, err := directusConfigHash(st.Dir)
	if err != nil {
		return fmt.Errorf("hash Directus config for %s: %w", st.Name, err)
	}
	if hash == "" {
		return nil
	}

	ledger, err := state.Load(ws.Root)
	if err != nil {
		return err
	}
	entry := ledger.Stacks[stackKey(st)]
	if entry != nil && entry.DirectusConfigHash == hash {
		fmt.Fprintln(out, muted("Directus configuration unchanged; skipping setup"))
		return nil
	}

	fmt.Fprintln(out, title("Directus"))
	if err := r.RecreateService(st.Dir, "directus"); err != nil {
		return err
	}
	if err := r.SetupDirectus(st.Dir); err != nil {
		return err
	}
	if !r.DryRun {
		if err := updateStackLedger(ws, st, func(entry *state.Stack) {
			entry.DirectusConfigHash = hash
		}); err != nil {
			return err
		}
	}
	return nil
}
