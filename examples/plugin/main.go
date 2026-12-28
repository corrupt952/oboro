// Command plugin demonstrates loading sandboxed Lua lint rules from Go.
package main

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/keywords"
)

//go:embed no_hardcoded_color.lua
var builtin string

type Expr struct {
	Kind   string `lua:"kind"`
	Name   string `lua:"name,omitempty"`
	Member string `lua:"member,omitempty"`
	Base   *Expr
	Start  int
	Finish int
}

type Finding struct {
	Norm, Message string
	Line, Column  int
}

type File struct {
	Path string
	Text string

	exprs    []*Expr
	norm     string
	findings []Finding
}

func (f *File) Exprs(kind string) []*Expr {
	var out []*Expr
	for _, e := range f.exprs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (f *File) Report(r struct {
	Node    *Expr
	Message string
}) error {
	if r.Node == nil {
		return errors.New("report needs a node")
	}
	before := f.Text[:r.Node.Start]
	f.findings = append(f.findings, Finding{
		Norm: f.norm, Message: r.Message,
		Line:   strings.Count(before, "\n") + 1,
		Column: len(before) - strings.LastIndexByte(before, '\n'),
	})
	return nil
}

type Norm struct {
	ID          string `lua:"id"`
	Description string
	Keywords    []string
	Setup       func(options map[string]any) (oboro.Value, error)
	Check       oboro.Function
}

func keywordHits(norms []Norm, files []*File) ([]uint64, error) {
	groups := make([][]string, len(norms))
	for i, n := range norms {
		groups[i] = n.Keywords
	}
	m, err := keywords.Compile(groups)
	if err != nil {
		return nil, err
	}
	hits := make([]uint64, len(files))
	for i, f := range files {
		hits[i] = m.Match(f.Text)
	}
	return hits, nil
}

func run(rules map[string]string, order []string, files []*File) error {
	L := oboro.New(
		oboro.WithLibs(oboro.LibSafe),
		oboro.WithTimeout(2*time.Second),
		oboro.WithMemoryLimit(64<<20),
	)
	defer L.Close()

	var norms []Norm
	if err := L.Set("norm", func(n Norm) error {
		if n.ID == "" {
			return errors.New("a norm needs an id")
		}
		norms = append(norms, n)
		return nil
	}); err != nil {
		return err
	}
	for _, name := range order {
		chunk, err := L.Load(rules[name], "@"+name)
		if err != nil {
			return err
		}
		if _, err := chunk.Call(); err != nil {
			return err
		}
	}
	var hits []uint64
	for i, n := range norms {
		if i%keywords.MaxGroups == 0 {
			var err error
			hits, err = keywordHits(norms[i:min(i+keywords.MaxGroups, len(norms))], files)
			if err != nil {
				return err
			}
		}
		state := oboro.Nil
		if n.Setup != nil {
			var err error
			if state, err = n.Setup(map[string]any{"types": []string{"Color", "UIColor"}}); err != nil {
				return fmt.Errorf("%s: setup: %w", n.ID, err)
			}
		}
		for j, f := range files {
			if hits[j]&(uint64(1)<<(i%keywords.MaxGroups)) == 0 {
				continue
			}
			f.norm = n.ID
			if _, err := n.Check.Call(f, state); err != nil {
				return fmt.Errorf("%s: %s: %w", n.ID, f.Path, err)
			}
		}
	}
	return nil
}

func parse(path, text string) *File {
	f := &File{Path: path, Text: text}
	ident := func(i int) int {
		for i < len(text) && (text[i] == '_' || text[i]|32 >= 'a' && text[i]|32 <= 'z' || text[i] >= '0' && text[i] <= '9') {
			i++
		}
		return i
	}
	for i := 0; i < len(text); {
		end := ident(i)
		if end == i {
			i++
			continue
		}
		e := &Expr{Kind: "ref", Name: text[i:end], Start: i, Finish: end}
		f.exprs = append(f.exprs, e)
		for end < len(text) && text[end] == '.' {
			next := ident(end + 1)
			if next == end+1 {
				break
			}
			e = &Expr{Kind: "member", Member: text[end+1 : next], Base: e, Start: i, Finish: next}
			f.exprs = append(f.exprs, e)
			end = next
		}
		i = end
	}
	return f
}

func main() {
	rules, order := map[string]string{}, []string{}
	for _, p := range os.Args[1:] {
		b, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		rules[p], order = string(b), append(order, p)
	}
	if len(order) == 0 {
		order = []string{"no_hardcoded_color.lua"}
		rules[order[0]] = builtin
	}
	files := []*File{
		parse("View.swift", "let danger = Color.red\nlet bg = Color.clear\nlet tint = UIColor.systemBlue\n"),
		parse("Theme.swift", "let accent = Theme.accent\n"),
	}
	if err := run(rules, order, files); err != nil {
		fmt.Fprintln(os.Stderr, "plugin:", err)
		os.Exit(3)
	}
	found := false
	for _, f := range files {
		for _, r := range f.findings {
			found = true
			fmt.Printf("%s:%d:%d: %s [%s]\n", f.Path, r.Line, r.Column, r.Message, r.Norm)
		}
	}
	if found {
		os.Exit(1)
	}
}
