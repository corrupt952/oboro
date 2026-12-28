package oboro

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestAPISurface(t *testing.T) {
	const file = "testdata/api.txt"
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Skip(err)
	}
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") ||
			strings.HasPrefix(name, "numloop_o") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil), IgnoreFuncBodies: true, Error: func(error) {}}
	pkg, _ := conf.Check("github.com/corrupt952/oboro", fset, files, nil)

	var lines []string
	qual := func(p *types.Package) string {
		if p == pkg {
			return ""
		}
		return p.Name()
	}
	show := func(line string, typ types.Type) {
		lines = append(lines, line)
		if strings.Contains(line, "invalid type") {
			t.Errorf("unresolved type: %s", line)
		}
		for _, n := range hiddenTypes(typ, pkg) {
			t.Errorf("unexported type %s in exported API: %s", n, line)
		}
	}
	for _, name := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(name)
		if !obj.Exported() {
			continue
		}
		tn, ok := obj.(*types.TypeName)
		if !ok {
			line := types.ObjectString(obj, qual)
			show(line, obj.Type())
			continue
		}
		under := obj.Type().Underlying()
		if st, ok := under.(*types.Struct); ok {
			show("type "+name+" struct", nil)
			for i := range st.NumFields() {
				if f := st.Field(i); f.Exported() {
					show("field "+name+"."+f.Name()+" "+types.TypeString(f.Type(), qual), f.Type())
				}
			}
		} else if name == "Option" {
			show("type Option", nil)
		} else {
			show("type "+name+" "+types.TypeString(under, qual), under)
		}
		set := types.NewMethodSet(types.NewPointer(tn.Type()))
		for i := range set.Len() {
			if m := set.At(i).Obj(); m.Exported() {
				show("method "+name+"."+m.Name()+strings.TrimPrefix(types.TypeString(m.Type(), qual), "func"), m.Type())
			}
		}
	}
	slices.Sort(lines)
	got := strings.Join(lines, "\n") + "\n"
	if os.Getenv("OBORO_UPDATE_API") != "" {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), "\r", "")), "\n")
	for _, l := range lines {
		if !slices.Contains(want, l) {
			t.Errorf("added: %s", l)
		}
	}
	for _, l := range want {
		if !slices.Contains(lines, l) {
			t.Errorf("removed: %s", l)
		}
	}
}

func hiddenTypes(typ types.Type, pkg *types.Package) (out []string) {
	switch t := typ.(type) {
	case *types.Named:
		if o := t.Obj(); o.Pkg() == pkg && !o.Exported() {
			out = append(out, o.Name())
		}
		for i := range t.TypeArgs().Len() {
			out = append(out, hiddenTypes(t.TypeArgs().At(i), pkg)...)
		}
	case *types.Map:
		out = append(hiddenTypes(t.Key(), pkg), hiddenTypes(t.Elem(), pkg)...)
	case interface{ Elem() types.Type }:
		out = hiddenTypes(t.Elem(), pkg)
	case *types.Signature:
		for _, tuple := range []*types.Tuple{t.Params(), t.Results()} {
			for i := range tuple.Len() {
				out = append(out, hiddenTypes(tuple.At(i).Type(), pkg)...)
			}
		}
	}
	return out
}
