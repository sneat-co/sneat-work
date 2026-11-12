package dailyfake

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeImportSuffix = "/daily4meetingus/dailyfake"

// offenders lists non-test .go files outside the dailyfake directory that
// import dailyfake.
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
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || filepath.Base(filepath.Dir(path)) == "dailyfake" {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			if strings.HasSuffix(strings.Trim(imp.Path.Value, `"`), fakeImportSuffix) {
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

func TestNoProductionImportsOfDailyfake(t *testing.T) {
	// backend root: .../backend/pkg/extensions/meetingus/daily4meetingus/dailyfake
	root := filepath.Join("..", "..", "..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal("backend root not found", err)
	}
	if bad := offenders(t, root); len(bad) > 0 {
		t.Fatalf("non-test packages import dailyfake: %v", bad)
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
import _ "example.com/m/meetingus/daily4meetingus/dailyfake"
`
	write("prod/prod.go", imp)
	write("prod/prod_test.go", imp)       // tests may import it
	write("dailyfake/inside.go", imp)     // the fake itself
	write("node_modules/bad/bad.go", imp) // skipped dir
	write("other/ok.go", "package x\nimport _ \"fmt\"\n")
	bad := offenders(t, dir)
	if len(bad) != 1 || filepath.Base(bad[0]) != "prod.go" {
		t.Fatal(bad)
	}
}

func TestNoWallClockInSource(t *testing.T) {
	for _, dir := range []string{".", "..", "../../provider4meetingus"} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			if strings.Contains(string(b), "time.Now(") || strings.Contains(string(b), "time.Since(") || strings.Contains(string(b), "time.Until(") {
				t.Fatalf("%s reads the wall clock", filepath.Join(dir, e.Name()))
			}
		}
	}
}
