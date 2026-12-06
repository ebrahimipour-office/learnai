package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"learninghub/internal/gosrc"
)

// Chapter project limits (section 16.7 item 3): starter files and tests together.
const (
	ProjectMaxFiles = 8
	ProjectMaxBytes = 64 << 10
)

// Project is the AI output for an end-of-chapter project (T19.1): a brief, starter files, the
// visible tests (their reference copy is kept in .internal/) and the AI-graded criteria.
type Project struct {
	Brief    string        `json:"brief"`
	Files    []ProjectFile `json:"files"`
	Tests    []ProjectFile `json:"tests"`
	Criteria []Criterion   `json:"criteria"`
}

type ProjectFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// ValidateAIProjectOutput checks the project against its schema, which already limits each path to a
// relative, lower-case .go name at most one folder deep, then checks the rules a schema cannot hold:
// at most ProjectMaxFiles files and ProjectMaxBytes in all, unique paths, starter files that are not
// tests, one package for every file, the gosrc import and directive rules, and at least one TestXxx.
func ValidateAIProjectOutput(data []byte) (Project, error) {
	var p Project
	if err := ensureInitialized(); err != nil {
		return p, err
	}
	if err := validateData(aiProjectSchema, data); err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, err
	}
	if n := len(p.Files) + len(p.Tests); n > ProjectMaxFiles {
		return p, fmt.Errorf("project has %d files, at most %d allowed", n, ProjectMaxFiles)
	}
	seen := map[string]bool{}
	size, pkg, tested := 0, "", false
	fset := token.NewFileSet()
	for i, f := range slices.Concat(p.Files, p.Tests) {
		test := i >= len(p.Files)
		if seen[f.Path] {
			return p, fmt.Errorf("%s: duplicate path", f.Path)
		}
		seen[f.Path] = true
		if !test && strings.HasSuffix(f.Path, "_test.go") {
			return p, fmt.Errorf("%s: a test file belongs in tests", f.Path)
		}
		if size += len(f.Content); size > ProjectMaxBytes {
			return p, fmt.Errorf("project is over %d bytes", ProjectMaxBytes)
		}
		ast, err := parser.ParseFile(fset, f.Path, f.Content, parser.ParseComments)
		if err != nil {
			return p, fmt.Errorf("%s: does not parse: %v", f.Path, err)
		}
		if pkg == "" {
			pkg = ast.Name.Name
		} else if ast.Name.Name != pkg {
			return p, fmt.Errorf("%s: package %s, want %s like the other files", f.Path, ast.Name.Name, pkg)
		}
		if gosrc.HasDirective(ast) {
			return p, fmt.Errorf("%s: carries a compiler directive or build constraint", f.Path)
		}
		allowed := gosrc.AnswerImport
		if test {
			allowed = func(s string) bool { return slices.Contains(gosrc.TestImports, s) }
		}
		for _, im := range ast.Imports {
			if s, _ := strconv.Unquote(im.Path.Value); !allowed(s) {
				return p, fmt.Errorf("%s: import %q is not allowed", f.Path, s)
			}
		}
		tested = tested || test && gosrc.HasTest(ast)
	}
	if !tested {
		return p, errors.New("no test file has a func TestXxx(t *testing.T)")
	}
	return p, nil
}
