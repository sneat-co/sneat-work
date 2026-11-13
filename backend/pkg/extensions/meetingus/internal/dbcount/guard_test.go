package dbcount

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const helperImportSuffix = "/meetingus/internal/dbcount"

// offenders lists non-test .go files outside the dbcount directory that
// import dbcount.
func isHelperDir(dir string) bool {
	return filepath.Base(dir) == "dbcount" && filepath.Base(filepath.Dir(dir)) == "internal"
}

func offenders(t *testing.T, root string) []string {
	t.Helper()
	var bad []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || isHelperDir(filepath.Dir(path)) {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			if strings.HasSuffix(strings.Trim(imp.Path.Value, `"`), helperImportSuffix) {
				bad = append(bad, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return bad
}

func TestNoProductionImportsOfDbcount(t *testing.T) {
	// backend root: .../backend/pkg/extensions/meetingus/internal/dbcount
	root := filepath.Join("..", "..", "..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal("backend root not found", err)
	}
	if bad := offenders(t, root); len(bad) > 0 {
		t.Fatalf("non-test packages import dbcount: %v", bad)
	}
}

func TestGuardDetectsViolation(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(dir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	imp := `package x
import _ "example.com/m/meetingus/internal/dbcount"
`
	write("prod/prod.go", imp)
	write("prod/prod_test.go", imp)       // tests may import it
	write("dbcount/inside.go", imp)       // the helper itself
	write("node_modules/bad/bad.go", imp) // skipped dir
	write("other/ok.go", "package x\nimport _ \"fmt\"\n")
	bad := offenders(t, dir)
	if len(bad) != 2 {
		t.Fatal(bad)
	}
}
