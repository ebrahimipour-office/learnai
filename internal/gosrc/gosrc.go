// Package gosrc holds the rules for Go source the app may run: which imports a generated test or an
// answer may use and which comments could change the build. Shared by evaluation and schema checks.
package gosrc

import (
	"go/ast"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TestImports is all a generated test may import: no file system, network, process or unsafe access,
// so a test the AI wrote (and a prompt injection could have shaped) can only call the answer and compare.
var TestImports = []string{"testing", "fmt", "strings", "strconv", "bytes", "errors", "sort", "slices", "maps", "cmp", "iter",
	"math", "math/bits", "math/rand", "math/rand/v2", "reflect", "unicode", "unicode/utf8", "time", "context", "sync", "sync/atomic",
	"container/heap", "container/list", "container/ring", "encoding/json", "regexp", "bufio", "io"}

// AnswerImport reports an import the answer may use when it is run: the user wrote the answer,
// but its starter came from the AI, so only computational std packages are allowed — no os, file system,
// network, process, syscall or unsafe access, and nothing outside the standard library
// (not text/template: its ParseFiles reads files, CR-89).
func AnswerImport(p string) bool {
	for _, fam := range []string{"math/", "unicode/", "encoding/", "sync/", "container/", "hash/"} {
		if strings.HasPrefix(p, fam) {
			return true
		}
	}
	return slices.Contains(TestImports, p) ||
		slices.Contains([]string{"path", "log", "html", "text/tabwriter", "text/scanner", "crypto/sha256", "crypto/sha1", "crypto/sha512", "crypto/md5"}, p)
}

// BuildConstraint reports a //go:build or // +build line, which could exclude a file from the build.
func BuildConstraint(f *ast.File) bool {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:build") || strings.HasPrefix(c.Text, "// +build") {
				return true
			}
		}
	}
	return false
}

// HasDirective reports a //go:, //line or +build comment anywhere in the file, which could reach
// the linker or change what is built.
func HasDirective(f *ast.File) bool {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:") || strings.HasPrefix(c.Text, "//line ") || strings.HasPrefix(c.Text, "// +build") {
				return true
			}
		}
	}
	return false
}

// HasTest reports a func TestXxx(t *testing.T) in the test file: without one go test passes vacuously.
func HasTest(f *ast.File) bool { return len(TestNames(f)) > 0 }

// TestNames lists the file's top-level func TestXxx(t *testing.T) in order: the tests go test runs.
func TestNames(f *ast.File) []string {
	var names []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || len(fn.Type.Params.List) != 1 {
			continue
		}
		// go test skips Testing and the like: the rune after Test must not be lower-case.
		if r, _ := utf8.DecodeRuneInString(fn.Name.Name[4:]); unicode.IsLower(r) {
			continue
		}
		star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "T" {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "testing" && len(fn.Type.Params.List[0].Names) <= 1 {
				names = append(names, fn.Name.Name)
			}
		}
	}
	return names
}
