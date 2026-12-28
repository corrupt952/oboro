//go:build linux || darwin

package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type mutant struct {
	ID   int    `json:"id"`
	File string `json:"file"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
	Func string `json:"func"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	Src  string `json:"src"`
}

func (m *mutant) key() string {
	return m.File + "|" + m.Func + "|" + m.Kind + "|" + m.Text + "|" + m.Src
}

type wrap struct {
	lo, hi    int
	depth     int
	pre, post string
	id        int
}

const runtimeSrc = `package %s

import (
	"os"
	"strconv"
)

var mutN, _ = strconv.Atoi(os.Getenv("OBORO_MUTANT"))

func mutD(id int) int {
	if mutN == id {
		return 1
	}
	if mutN == id+1 {
		return -1
	}
	return 0
}

func mutS(id int) int {
	if mutN == id {
		return -1
	}
	return 1
}
`

type inst struct {
	fset   *token.FileSet
	info   *types.Info
	pkg    *types.Package
	src    []byte
	name   string
	lines  []string
	wraps  []wrap
	muts   []mutant
	fn     string
	depth  int
	parent map[ast.Node]ast.Node
	skip   map[int]bool
}

func (x *inst) off(p token.Pos) int { return x.fset.PositionFor(p, false).Offset }
func (x *inst) text(n ast.Node) string {
	return string(x.src[x.off(n.Pos()):x.off(n.End())])
}

func (x *inst) add(n ast.Node, order int, kind, pre, post string) {
	p := x.fset.PositionFor(n.Pos(), false)
	t := strings.Join(strings.Fields(x.text(n)), " ")
	if len(t) > 90 {
		t = t[:90]
	}
	if len(x.muts) == 0 {
		x.muts = append(x.muts, mutant{})
	}
	id := len(x.muts)
	mk := func(k string) {
		x.muts = append(x.muts, mutant{ID: len(x.muts), File: x.name, Line: p.Line, Col: p.Column, Func: x.fn, Kind: k,
			Text: t, Src: strings.TrimSpace(x.lines[p.Line-1])})
	}
	if kind == "const" {
		mk("const+1")
		mk("const-1")
	} else {
		mk(kind)
	}
	if x.skip[id] {
		return
	}
	f := func(s string) string { return strings.ReplaceAll(s, "%d", strconv.Itoa(id)) }
	x.wraps = append(x.wraps, wrap{x.off(n.Pos()), x.off(n.End()), x.depth*16 + order, f(pre), f(post), id})
}

func (x *inst) typeName(t types.Type) string {
	return types.TypeString(t, func(p *types.Package) string {
		if p == x.pkg {
			return ""
		}
		return p.Name()
	})
}

func (x *inst) isConst(e ast.Expr) bool { return x.info.Types[e].Value != nil }

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

func (x *inst) cond(e ast.Expr, loop bool) {
	if x.isConst(e) {
		return
	}
	if !loop {
		x.add(e, 0, "cond-true", "(mutN == %d || (", "))")
	}
	x.add(e, 1, "cond-false", "(mutN != %d && (", "))")
}

var swaps = map[token.Token]token.Token{
	token.LSS: token.LEQ, token.LEQ: token.LSS, token.GTR: token.GEQ, token.GEQ: token.GTR,
	token.MUL: token.ADD, token.QUO: token.MUL, token.REM: token.QUO,
	token.AND: token.OR, token.OR: token.AND, token.XOR: token.OR, token.SHL: token.SHR, token.SHR: token.SHL,
	token.AND_NOT: token.AND,
}

func (x *inst) binary(e *ast.BinaryExpr) {
	if x.isConst(e) {
		return
	}
	switch e.Op {
	case token.LAND:
		x.add(e.X, 2, "drop-and", "(mutN == %d || (", "))")
		x.add(e.Y, 2, "drop-and", "(mutN == %d || (", "))")
	case token.LOR:
		x.add(e.X, 2, "drop-or", "(mutN != %d && (", "))")
		x.add(e.Y, 2, "drop-or", "(mutN != %d && (", "))")
	case token.LSS, token.LEQ, token.GTR, token.GEQ:
		alt := "(" + x.text(e.X) + ") " + swaps[e.Op].String() + " (" + x.text(e.Y) + ")"
		x.add(e, 3, "bound "+e.Op.String()+"→"+swaps[e.Op].String(), "(mutN != %d && (", ") || mutN == %d && "+alt+")")
	case token.EQL, token.NEQ:
		switch p := x.parent[e].(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.CaseClause:
			return
		case *ast.BinaryExpr:
			if p.Op == token.LAND || p.Op == token.LOR {
				return
			}
		}
		x.add(e, 3, "negate", "((", ") != (mutN == %d))")
	default:
		t := x.info.Types[e].Type
		b, ok := t.Underlying().(*types.Basic)
		if !ok || b.Info()&types.IsNumeric == 0 || b.Info()&types.IsUntyped != 0 {
			return
		}
		if e.Op == token.ADD || e.Op == token.SUB {
			if !x.isConst(e.Y) {
				x.add(e.Y, 3, "sign", "((", ")*"+x.conv(t)+"(mutS(%d)))")
			}
			return
		}
		to, ok := swaps[e.Op]
		if !ok {
			return
		}
		alt := "(" + x.text(e.X) + ") " + to.String() + " (" + x.text(e.Y) + ")"
		x.add(e, 3, "op "+e.Op.String()+"→"+to.String(),
			"func() "+x.typeName(t)+" { if mutN == %d { return "+alt+" }; return ", " }()")
	}
}

func (x *inst) conv(t types.Type) string { return "(" + x.typeName(t) + ")" }

func (x *inst) lit(e ast.Expr) {
	tv := x.info.Types[e]
	b, ok := tv.Type.Underlying().(*types.Basic)
	if !ok || b.Info()&types.IsNumeric == 0 || b.Info()&(types.IsUntyped|types.IsComplex) != 0 || tv.Value.Kind() == constant.String {
		return
	}
	has := false
	ast.Inspect(e, func(n ast.Node) bool {
		if l, ok := n.(*ast.BasicLit); ok && l.Kind != token.STRING {
			has = true
		}
		return true
	})
	if !has {
		return
	}
	c := x.conv(tv.Type)
	x.add(e, 4, "const", c+"("+c+"(", ")+"+c+"(mutD(%d)))")
}

func (x *inst) walk(n ast.Node) {
	if n == nil {
		return
	}
	x.depth++
	defer func() { x.depth-- }()
	if e, ok := n.(ast.Expr); ok {
		if tv, ok := x.info.Types[e]; ok && tv.IsType() {
			return
		} else if ok && tv.Value != nil {
			x.lit(e)
			return
		}
	}
	switch s := n.(type) {
	case *ast.GenDecl:
		if s.Tok == token.CONST || s.Tok == token.TYPE || s.Tok == token.IMPORT {
			return
		}
	case *ast.FuncDecl:
		if s.Body == nil {
			return
		}
		x.fn = s.Name.Name
		if s.Recv != nil && len(s.Recv.List) > 0 {
			x.fn = strings.TrimPrefix(x.text(s.Recv.List[0].Type), "*") + "." + x.fn
		}
		x.ending(s.Type, s.Body)
		x.walk(s.Body)
		x.fn = ""
		return
	case *ast.FuncLit:
		x.ending(s.Type, s.Body)
		x.walk(s.Body)
		return
	case *ast.IfStmt:
		x.cond(s.Cond, false)
	case *ast.ForStmt:
		if s.Cond != nil {
			x.cond(s.Cond, true)
		}
	case *ast.SwitchStmt:
		if s.Tag == nil {
			for _, c := range s.Body.List {
				for _, e := range c.(*ast.CaseClause).List {
					x.cond(e, false)
				}
			}
		}
	case *ast.CaseClause:
		for _, e := range s.List {
			if !x.isConst(e) {
				x.walk(e)
			}
		}
		for _, b := range s.Body {
			x.walk(b)
		}
		return
	case *ast.BinaryExpr:
		x.binary(s)
	case *ast.KeyValueExpr:
		if !x.isConst(s.Key) {
			if _, ok := s.Key.(*ast.Ident); !ok {
				x.walk(s.Key)
			}
		}
		x.walk(s.Value)
		return
	case *ast.SelectorExpr:
		x.walk(s.X)
		return
	}
	if s, ok := n.(ast.Stmt); ok {
		x.stmt(s)
	}
	for _, c := range children(n) {
		x.walk(c)
	}
}

func (x *inst) ending(t *ast.FuncType, b *ast.BlockStmt) {
	if t.Results != nil {
		p := x.off(b.Rbrace)
		x.wraps = append(x.wraps, wrap{lo: p, hi: p, depth: 0, pre: "\npanic(\"mutate: reached end of function without returning\")\n"})
	}
}

func (x *inst) stmt(s ast.Stmt) {
	switch p := x.parent[s].(type) {
	case *ast.BlockStmt, *ast.CaseClause, *ast.LabeledStmt:
	default:
		_ = p
		return
	}
	kind := ""
	switch s := s.(type) {
	case *ast.AssignStmt:
		if s.Tok == token.DEFINE {
			return
		}
		blank := true
		for _, l := range s.Lhs {
			if i, ok := l.(*ast.Ident); !ok || i.Name != "_" {
				blank = false
			}
		}
		if blank {
			return
		}
		kind = "del-assign"
	case *ast.IncDecStmt:
		kind = "del-incdec"
	case *ast.ExprStmt:
		if c, ok := unparen(s.X).(*ast.CallExpr); ok {
			if i, ok := c.Fun.(*ast.Ident); ok && i.Name == "panic" {
				return
			}
		}
		kind = "del-call"
	case *ast.DeferStmt:
		kind = "del-defer"
	case *ast.ReturnStmt:
		if len(s.Results) == 0 || x.parent[s] != nil {
			kind = "del-return"
		}
	case *ast.BranchStmt:
		if s.Tok == token.FALLTHROUGH {
			return
		}
		kind = "del-" + s.Tok.String()
	}
	if kind != "" {
		x.add(s, 0, kind, "if mutN != %d { ", " }")
	}
}

func children(n ast.Node) []ast.Node {
	var r []ast.Node
	first := true
	ast.Inspect(n, func(c ast.Node) bool {
		if first {
			first = false
			return true
		}
		if c != nil {
			r = append(r, c)
		}
		return false
	})
	return r
}

func (x *inst) render() string {
	type ev struct {
		off, depth int
		open       bool
		s          string
		seq        int
	}
	var es []ev
	for i, w := range x.wraps {
		es = append(es, ev{w.lo, w.depth, true, w.pre, i})
		if w.post != "" {
			es = append(es, ev{w.hi, w.depth, false, w.post, i})
		}
	}
	sort.SliceStable(es, func(i, j int) bool {
		a, b := es[i], es[j]
		if a.off != b.off {
			return a.off < b.off
		}
		if a.open != b.open {
			return !a.open
		}
		if a.open {
			return a.depth < b.depth
		}
		return a.depth > b.depth
	})
	var o strings.Builder
	at := 0
	for _, e := range es {
		o.Write(x.src[at:e.off])
		at = e.off
		o.WriteString(e.s)
	}
	o.Write(x.src[at:])
	return o.String()
}

var idRE = regexp.MustCompile(`mut(?:N [!=]= |[DS]\()(\d+)`)

func instrument(root, file string) (pkgName, out string, muts []mutant, dropped int, err error) {
	dir := filepath.Dir(file)
	src, err := os.ReadFile(file)
	if err != nil {
		return
	}
	rel, _ := filepath.Rel(root, file)
	skip := map[int]bool{}
	names, err := goFiles(dir)
	if err != nil {
		return
	}
	imp := importer.ForCompiler(token.NewFileSet(), "source", nil)
	check := func(over string) (*token.FileSet, *ast.File, *types.Info, *types.Package, []types.Error) {
		fset := token.NewFileSet()
		var fs []*ast.File
		var target *ast.File
		var errs []types.Error
		for _, n := range names {
			var s any
			if n == filepath.Base(file) {
				if s = src; over != "" {
					s = over
				}
			}
			f, e := parser.ParseFile(fset, filepath.Join(dir, n), s, parser.ParseComments)
			if e != nil {
				err = e
				return fset, nil, nil, nil, nil
			}
			fs = append(fs, f)
			if n == filepath.Base(file) {
				target = f
			}
		}
		if over != "" {
			f, _ := parser.ParseFile(fset, "mutate_rt.go", fmt.Sprintf(runtimeSrc, target.Name.Name), 0)
			fs = append(fs, f)
		}
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
		conf := types.Config{Importer: imp, Error: func(e error) {
			if t, ok := e.(types.Error); ok && !t.Soft {
				errs = append(errs, t)
			}
		}}
		pkg, _ := conf.Check(target.Name.Name, fset, fs, info)
		return fset, target, info, pkg, errs
	}
	fset, target, info, pkg, errs := check("")
	if err != nil {
		return
	}
	if len(errs) > 0 {
		err = fmt.Errorf("original source failed type check: %v", errs[0])
		return
	}
	parent := map[ast.Node]ast.Node{}
	var stack []ast.Node
	ast.Inspect(target, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			parent[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		return true
	})
	for round := 0; round < 20; round++ {
		x := &inst{fset: fset, info: info, pkg: pkg, src: src, name: rel, lines: strings.Split(string(src), "\n"), parent: parent, skip: skip}
		for _, d := range target.Decls {
			x.walk(d)
		}
		out = x.render()
		f2, _, _, _, errs := check(out)
		if err != nil {
			return
		}
		if len(errs) == 0 {
			for _, m := range x.muts {
				if m.ID != 0 && !skip[m.ID] && !(m.Kind == "const-1" && skip[m.ID-1]) {
					muts = append(muts, m)
				}
			}
			return target.Name.Name, out, muts, len(skip), nil
		}
		ls := strings.Split(out, "\n")
		n := len(skip)
		for _, e := range errs {
			l := f2.PositionFor(e.Pos, false).Line
			if l < 1 || l > len(ls) {
				continue
			}
			for _, m := range idRE.FindAllStringSubmatch(ls[l-1], -1) {
				id, _ := strconv.Atoi(m[1])
				skip[id] = true
			}
		}
		if len(skip) == n {
			err = fmt.Errorf("cannot map type-check error to any mutant: %v", errs[0])
			return
		}
	}
	err = fmt.Errorf("type check failed")
	return
}
