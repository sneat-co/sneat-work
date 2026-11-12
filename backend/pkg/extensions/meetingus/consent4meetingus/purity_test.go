package consent4meetingus_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func usesTimeNow(file *ast.File) bool {
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && sel.Sel.Name == "Now" {
				found = true
			}
		}
		return true
	})
	return found
}

// TestPackageIsPure forbids any use of the wall clock (a call or the
// function passed as a value) and any non-standard-library import in the
// non-test sources of this package and consenttest.
func TestPackageIsPure(t *testing.T) {
	const self = "github.com/sneat-co/sneat-work/backend/pkg/extensions/meetingus/consent4meetingus"
	for _, dir := range []string{".", "consenttest"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		checked := 0
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			checked++
			file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range file.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				first, _, _ := strings.Cut(p, "/")
				if strings.Contains(first, ".") && !strings.HasPrefix(p, self) {
					t.Errorf("%s imports non-stdlib %s", f, p)
				}
			}
			if usesTimeNow(file) {
				t.Errorf("%s uses time.Now", f)
			}
		}
		if checked == 0 {
			t.Fatalf("no sources found in %s", dir)
		}
	}
}

// The detector itself must catch both forms.
func TestPurityDetectorCatchesBothForms(t *testing.T) {
	for _, src := range []string{
		"package x\nimport \"time\"\nvar _ = time.Now()\n",
		"package x\nimport \"time\"\nvar _ = time.Now\n",
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !usesTimeNow(file) {
			t.Errorf("not detected: %q", src)
		}
	}
}
