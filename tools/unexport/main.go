package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var renames = map[string]string{
	"Closure":  "closure",
	"Frame":    "frame",
	"GoFunc":   "goFunc",
	"Instr":    "instr",
	"LocVar":   "locVar",
	"Node":     "node",
	"Op":       "opcode",
	"Proto":    "proto",
	"String":   "strObj",
	"UpDesc":   "upvalDesc",
	"Upval":    "upval",
	"Userdata": "userdata",
}

var plainWords = map[string]bool{"Closure": true, "Frame": true, "Node": true, "Op": true, "String": true, "Userdata": true}

var configs = []config{
	{"linux", "amd64", nil},
	{"linux", "amd64", []string{"nonumloop"}},
	{"linux", "amd64", []string{"race"}},
	{"windows", "amd64", nil},
	{"darwin", "arm64", nil},
	{"linux", "386", nil},
	{"js", "wasm", nil},
	{"wasip1", "wasm", nil},
	{"plan9", "amd64", nil},
}

type config struct {
	goos, goarch string
	tags         []string
}

func (c config) String() string {
	return strings.Join(append([]string{c.goos + "/" + c.goarch}, c.tags...), ",")
}

func newName(obj types.Object) string {
	switch obj := obj.(type) {
	case *types.TypeName:
		return renames[obj.Name()]
	case *types.Const:
		if rest, ok := strings.CutPrefix(obj.Name(), "Op"); ok && rest != "" && unicode.IsUpper(rune(rest[0])) {
			return "op" + rest
		}
	}
	return ""
}

type unit struct {
	path  string
	files []string
}

type tool struct {
	root, module string
	src          map[string][]byte
	dirs         []string

	edits    map[string]map[int]edit
	names    map[string]string
	std      map[string]types.Importer
	problems map[string]bool
	seen     map[string]bool
}

type edit struct{ old, new string }

func main() {
	dry := flag.Bool("n", false, "print files to modify without writing")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: unexport [-n] module-root")
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *dry); err != nil {
		fmt.Fprintln(os.Stderr, "unexport:", err)
		os.Exit(1)
	}
}

func run(root string, dry bool) error {
	t := &tool{src: map[string][]byte{}, std: map[string]types.Importer{}}
	var err error
	if t.root, err = filepath.Abs(root); err != nil {
		return err
	}
	if err = t.read(); err != nil {
		return err
	}
	if err = t.scan(); err != nil {
		return err
	}
	if len(t.names) == 0 {
		fmt.Println("nothing to rename")
		return nil
	}

	names, orig := t.names, maps.Clone(t.src)
	changed := slices.Sorted(maps.Keys(t.edits))
	count := 0
	for _, file := range changed {
		count += len(t.edits[file])
		if t.src[file], err = apply(t.src[file], t.edits[file]); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	if err = t.scan(); err != nil {
		return fmt.Errorf("rewritten code is invalid (nothing written): %w", err)
	}
	if len(t.names) != 0 {
		return fmt.Errorf("remaining symbols after rewrite (nothing written): %v", slices.Sorted(maps.Keys(t.names)))
	}
	for _, file := range changed {
		if bytes.Equal(orig[file], t.src[file]) {
			continue
		}
		if dry {
			fmt.Println(file)
		} else if err = os.WriteFile(file, t.src[file], 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("%d symbols, %d edits, %d files\n", len(names), count, len(changed))
	for _, old := range slices.Sorted(maps.Keys(names)) {
		if !strings.HasPrefix(old, "Op") || old == "Op" {
			fmt.Printf("  %s -> %s\n", old, names[old])
		}
	}
	return nil
}

func (t *tool) read() error {
	mod, err := os.ReadFile(filepath.Join(t.root, "go.mod"))
	if err != nil {
		return err
	}
	m := regexp.MustCompile(`(?m)^module\s+(\S+)`).FindSubmatch(mod)
	if m == nil {
		return errors.New("missing module directive in go.mod")
	}
	t.module = string(m[1])
	return filepath.WalkDir(t.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != t.root && (name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			t.dirs = append(t.dirs, path)
			return nil
		}
		if strings.HasSuffix(name, ".go") {
			t.src[path], err = os.ReadFile(path)
		}
		return err
	})
}

func (t *tool) scan() error {
	t.edits, t.names = map[string]map[int]edit{}, map[string]string{}
	t.problems, t.seen = map[string]bool{}, map[string]bool{}
	for _, c := range configs {
		l, err := t.loader(c)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(l.units, func(u unit) bool {
			return slices.ContainsFunc(u.files, func(f string) bool { return !t.seen[f] })
		}) {
			continue
		}
		if err := l.load(); err != nil {
			return fmt.Errorf("%v: %w", c, err)
		}
	}
	for file := range t.src {
		if !t.seen[file] {
			t.problems[t.rel(file)+": unread in all configs; add a matching entry to configs"] = true
		}
	}
	if len(t.problems) > 0 {
		return errors.New("cannot safely rename (nothing written)\n  " + strings.Join(slices.Sorted(maps.Keys(t.problems)), "\n  "))
	}
	return nil
}

func (t *tool) rel(file string) string {
	if r, err := filepath.Rel(t.root, file); err == nil {
		return r
	}
	return file
}

type loader struct {
	*tool
	cfg     config
	fset    *token.FileSet
	units   []unit
	pkgs    map[string]*types.Package
	std     types.Importer
	parsed  map[string]*ast.File
	loading map[string]bool
}

func (t *tool) loader(c config) (*loader, error) {
	l := &loader{tool: t, cfg: c, fset: token.NewFileSet(), pkgs: map[string]*types.Package{},
		parsed: map[string]*ast.File{}, loading: map[string]bool{}}
	ctx := l.context()
	for _, dir := range t.dirs {
		path := t.module
		if dir != t.root {
			path += "/" + filepath.ToSlash(t.rel(dir))
		}
		in, ext := unit{path: path}, unit{path: path + "_test"}
		for _, file := range slices.Sorted(maps.Keys(t.src)) {
			if filepath.Dir(file) != dir {
				continue
			}
			ok, err := ctx.MatchFile(dir, filepath.Base(file))
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			f, err := parser.ParseFile(l.fset, file, t.src[file], parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			l.parsed[file] = f
			if strings.HasSuffix(file, "_test.go") && strings.HasSuffix(f.Name.Name, "_test") {
				ext.files = append(ext.files, file)
			} else {
				in.files = append(in.files, file)
			}
		}
		for _, u := range []unit{in, ext} {
			if len(u.files) > 0 {
				l.units = append(l.units, u)
			}
		}
	}
	return l, nil
}

func (l *loader) context() build.Context {
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.BuildTags, ctx.CgoEnabled = l.cfg.goos, l.cfg.goarch, l.cfg.tags, false
	if ctx.GOARCH == "386" || ctx.GOARCH == "wasm" {
		ctx.ToolTags = slices.DeleteFunc(slices.Clone(ctx.ToolTags), func(s string) bool {
			return strings.HasPrefix(s, "goexperiment.regabi")
		})
	}
	return ctx
}

func (l *loader) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if path != l.module && !strings.HasPrefix(path, l.module+"/") {
		return l.std.Import(path)
	}
	if p := l.pkgs[path]; p != nil {
		return p, nil
	}
	if l.loading[path] {
		return nil, fmt.Errorf("import cycle: %s", path)
	}
	l.loading[path] = true
	for _, u := range l.units {
		if u.path == path {
			var files []string
			for _, f := range u.files {
				if !strings.HasSuffix(f, "_test.go") {
					files = append(files, f)
				}
			}
			p, _, err := l.check(path, files)
			l.pkgs[path] = p
			return p, err
		}
	}
	return nil, fmt.Errorf("package not found: %s", path)
}

// stdlib parses only stdlib declarations from source; go/importer's "source" re-scans directories on every import.
type stdlib struct {
	ctx  build.Context
	pkgs map[string]*types.Package
}

func (s *stdlib) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if p := s.pkgs[path]; p != nil {
		return p, nil
	}
	src := filepath.Join(s.ctx.GOROOT, "src")
	dir := filepath.Join(src, filepath.FromSlash(path))
	if _, err := os.Stat(dir); err != nil {
		dir = filepath.Join(src, "vendor", filepath.FromSlash(path))
	}
	bp, err := s.ctx.ImportDir(dir, 0)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	conf := types.Config{Importer: s, IgnoreFuncBodies: true, FakeImportC: true, Sizes: types.SizesFor("gc", s.ctx.GOARCH)}
	p, err := conf.Check(path, fset, files, nil)
	if err != nil {
		return nil, err
	}
	s.pkgs[path] = p
	return p, nil
}

func (l *loader) check(path string, files []string) (*types.Package, *types.Info, error) {
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Scopes: map[ast.Node]*types.Scope{}}
	var asts []*ast.File
	for _, f := range files {
		asts = append(asts, l.parsed[f])
	}
	var errs []error
	conf := types.Config{Importer: l, Sizes: types.SizesFor("gc", l.cfg.goarch),
		Error: func(err error) {
			if len(errs) < 20 {
				errs = append(errs, err)
			}
		}}
	p, _ := conf.Check(path, l.fset, asts, info)
	return p, info, errors.Join(errs...)
}

func (l *loader) load() error {
	key := l.cfg.goos + "/" + l.cfg.goarch
	if l.tool.std[key] == nil {
		l.tool.std[key] = &stdlib{ctx: l.context(), pkgs: map[string]*types.Package{}}
	}
	l.std = l.tool.std[key]
	for _, u := range l.units {
		if !slices.ContainsFunc(u.files, func(f string) bool { return !l.seen[f] }) {
			continue
		}
		pkg, info, err := l.check(u.path, u.files)
		if err != nil {
			return err
		}
		l.collect(pkg, info, u)
		for _, f := range u.files {
			l.seen[f] = true
		}
	}
	return nil
}

func (l *loader) target(obj types.Object) string {
	if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != l.module {
		return ""
	}
	if v, ok := obj.(*types.Var); ok && v.Embedded() {
		typ := v.Type()
		if p, ok := typ.(*types.Pointer); ok {
			typ = p.Elem()
		}
		switch n := typ.(type) {
		case *types.Named:
			return l.target(n.Obj())
		case *types.Alias:
			return l.target(n.Obj())
		}
		return ""
	}
	if obj.Parent() != obj.Pkg().Scope() {
		return ""
	}
	return newName(obj)
}

func (l *loader) problem(pos token.Pos, format string, a ...any) {
	p := l.fset.Position(pos)
	l.problems[fmt.Sprintf("%s:%d: ", l.rel(p.Filename), p.Line)+fmt.Sprintf(format, a...)] = true
}

func (l *loader) add(pos token.Pos, old, new string) {
	p := l.fset.Position(pos)
	m := l.edits[p.Filename]
	if m == nil {
		m = map[int]edit{}
		l.edits[p.Filename] = m
	}
	m[p.Offset] = edit{old, new}
}

func (l *loader) collect(pkg *types.Package, info *types.Info, u unit) {
	inside := pkg.Path() == l.module
	names := map[string]string{}
	ident := func(id *ast.Ident, obj types.Object) {
		to := l.target(obj)
		if to == "" {
			return
		}
		if !inside {
			l.problem(id.Pos(), "%s is referenced outside the package", id.Name)
			return
		}
		l.add(id.Pos(), id.Name, to)
		l.names[id.Name] = to
		names[id.Name] = to
		// Field selectors and names are not lexically scoped, so they cannot be shadowed.
		if v, ok := obj.(*types.Var); ok && v.IsField() {
			return
		}
		scope := pkg.Scope().Innermost(id.Pos())
		if scope == nil {
			return
		}
		if s, other := scope.LookupParent(to, id.Pos()); other != nil && s != pkg.Scope() && s != types.Universe {
			l.problem(id.Pos(), "%s -> %s is shadowed by %s (%v)", id.Name, to, other.Name(), l.fset.Position(other.Pos()))
		}
	}
	for id, obj := range info.Defs {
		ident(id, obj)
	}
	for id, obj := range info.Uses {
		ident(id, obj)
	}
	if !inside {
		return
	}
	for old, to := range names {
		if other := pkg.Scope().Lookup(to); other != nil {
			l.problem(other.Pos(), "%s -> %s conflicts with existing %s", old, to, to)
		}
		if types.Universe.Lookup(to) != nil {
			l.problem(pkg.Scope().Lookup(old).Pos(), "%s -> %s conflicts with predeclared identifier", old, to)
		}
		for i := range pkg.Scope().NumChildren() {
			if other := pkg.Scope().Child(i).Lookup(to); other != nil {
				l.problem(other.Pos(), "%s -> %s conflicts with import name", old, to)
			}
		}
	}
	for _, file := range u.files {
		l.comments(l.parsed[file], names)
	}
}

var word = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

func (l *loader) comments(f *ast.File, names map[string]string) {
	// Keep the leading word on doc comments for non-target declarations sharing a plainWord name (e.g. String method).
	keep := map[token.Pos]bool{}
	doc := func(g *ast.CommentGroup, name string) {
		if g != nil && plainWords[name] {
			keep[g.Pos()] = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			doc(n.Doc, n.Name.Name)
		case *ast.Field:
			for _, id := range n.Names {
				doc(n.Doc, id.Name)
				doc(n.Comment, id.Name)
			}
		}
		return true
	})
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:") {
				continue
			}
			first := true
			for _, m := range word.FindAllStringIndex(c.Text, -1) {
				w := c.Text[m[0]:m[1]]
				skip := first && keep[c.Pos()]
				first = false
				if to := names[w]; to != "" && !skip && refers(w, c.Text[:m[0]], c.Text[m[1]:]) {
					l.add(c.Pos()+token.Pos(m[0]), w, to)
				}
			}
		}
	}
}

func refers(w, before, after string) bool {
	prev, _ := utf8.DecodeLastRuneInString(before)
	if strings.ContainsRune(".\"'-/", prev) && before != "//" {
		return false
	}
	if !plainWords[w] {
		return true
	}
	if prev == '*' {
		return true
	}
	if len(after) > 1 && after[0] == '.' && word.MatchString(after[1:2]) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(strings.TrimPrefix(after, " "))
	return unicode.In(next, unicode.Hiragana, unicode.Katakana, unicode.Han)
}

func apply(src []byte, edits map[int]edit) ([]byte, error) {
	formatted := func(b []byte) bool { f, err := format.Source(b); return err == nil && bytes.Equal(f, b) }(src)
	var out []byte
	at := 0
	for _, off := range slices.Sorted(maps.Keys(edits)) {
		e := edits[off]
		if off < at || !bytes.HasPrefix(src[off:], []byte(e.old)) {
			return nil, errors.New("edit offset mismatch: " + e.old + " @" + strconv.Itoa(off))
		}
		out = append(append(out, src[at:off]...), e.new...)
		at = off + len(e.old)
	}
	out = append(out, src[at:]...)
	if !formatted {
		return out, nil
	}
	return format.Source(out)
}
