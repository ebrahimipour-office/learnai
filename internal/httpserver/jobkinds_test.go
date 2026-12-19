package httpserver

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"testing"
)

// CR-87: the /jobs kind filter offers every domain.JobKind; a new kind fails here until it is added.
func TestJobKindsCoverDomain(t *testing.T) {
	pkgs, err := parser.ParseDir(token.NewFileSet(), "../domain", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, p := range pkgs {
		for _, f := range p.Files {
			for _, d := range f.Decls {
				g, ok := d.(*ast.GenDecl)
				if !ok || g.Tok != token.CONST {
					continue
				}
				for _, s := range g.Specs {
					v := s.(*ast.ValueSpec)
					if id, ok := v.Type.(*ast.Ident); ok && id.Name == "JobKind" {
						for _, val := range v.Values {
							k, _ := strconv.Unquote(val.(*ast.BasicLit).Value)
							want = append(want, k)
						}
					}
				}
			}
		}
	}
	slices.Sort(want)
	got := slices.Sorted(slices.Values(jobKinds))
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("jobKinds = %v, domain kinds = %v", got, want)
	}
}
