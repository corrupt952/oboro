package main

import (
	"strings"
	"testing"
)

func TestKeywordBatchesPreserveRuleOrder(t *testing.T) {
	const src = `
		for i = 1, 66 do
			local key = i == 1 and "Color" or i == 64 and "UIColor" or i == 65 and "red" or "missing"
			norm {
				id = tostring(i), keywords = {key},
				check = function(file)
					file:report { node = file:exprs("member")[1], message = key }
				end
			}
		end`
	f := parse("A.swift", strings.Repeat(" ", 1024)+"UIColor.red")
	if err := run(map[string]string{"check": src}, []string{"check"}, []*File{f}); err != nil {
		t.Fatal(err)
	}
	if len(f.findings) != 3 || f.findings[0].Norm != "1" || f.findings[1].Norm != "64" || f.findings[2].Norm != "65" {
		t.Fatal(f.findings)
	}
}

func TestBuiltinColorNames(t *testing.T) {
	a := parse("A.swift", "Theme.red")
	b := parse("B.swift", "Color.clear UIColor.red Color.blue")
	if err := run(map[string]string{"check": builtin}, []string{"check"}, []*File{a, b}); err != nil {
		t.Fatal(err)
	}
	if len(a.findings) != 0 || len(b.findings) != 2 || b.findings[0].Column != 13 || b.findings[1].Column != 25 {
		t.Fatal(a.findings, b.findings)
	}
}

func TestKeywordBatchesMultipleFiles(t *testing.T) {
	const src = `
		local keys = { [1] = "Alpha", [32] = "Beta", [64] = "Gamma", [65] = "Delta", [67] = "Epsilon" }
		for i = 1, 67 do
			local key = keys[i] or "missing"
			norm {
				id = tostring(i), keywords = {key},
				check = function(file)
					file:report { node = file:exprs("member")[1], message = key }
				end
			}
		end`
	pad := strings.Repeat(" ", 1024)
	files := []*File{
		parse("full.swift", pad+"Alpha.a Beta.b Gamma.c Delta.d Epsilon.e"),
		parse("partial.swift", pad+"Beta.b Delta.d"),
		parse("batch1.swift", "Alpha.a Gamma.c"),
		parse("batch2.swift", pad+"Epsilon.e"),
		parse("none.swift", pad+"Theme.other"),
	}
	if err := run(map[string]string{"check": src}, []string{"check"}, files); err != nil {
		t.Fatal(err)
	}
	wants := [][]string{
		{"1", "32", "64", "65", "67"},
		{"32", "65"},
		{"1", "64"},
		{"67"},
		nil,
	}
	for i, want := range wants {
		got := files[i].findings
		if len(got) != len(want) {
			t.Fatalf("%s: got %v, want %v", files[i].Path, got, want)
		}
		for j, id := range want {
			if got[j].Norm != id {
				t.Fatalf("%s[%d]: got %q, want %q", files[i].Path, j, got[j].Norm, id)
			}
		}
	}
}

func TestKeywordMixEmptyOmittedAndKeyworded(t *testing.T) {
	const src = `
		local function report(file)
			file:report { node = file:exprs("member")[1], message = "hit" }
		end
		norm { id = "omitted", check = report }
		norm { id = "empty", keywords = {}, check = report }
		norm { id = "blank", keywords = {""}, check = report }
		norm { id = "target", keywords = {"Target"}, check = report }
		for i = 1, 16 do
			norm { id = "unused" .. i, keywords = {"Unused" .. i}, check = report }
		end`
	pad := strings.Repeat(" ", 1024)
	files := []*File{
		parse("plain.swift", pad+"Theme.red"),
		parse("target.swift", pad+"Target.red"),
		parse("short.swift", "Theme.red"),
	}
	if err := run(map[string]string{"check": src}, []string{"check"}, files); err != nil {
		t.Fatal(err)
	}
	wants := [][]string{
		{"omitted", "empty", "blank"},
		{"omitted", "empty", "blank", "target"},
		{"omitted", "empty", "blank"},
	}
	for i, want := range wants {
		got := files[i].findings
		if len(got) != len(want) {
			t.Fatalf("%s: got %v, want %v", files[i].Path, got, want)
		}
		for j, id := range want {
			if got[j].Norm != id {
				t.Fatalf("%s[%d]: got %q, want %q", files[i].Path, j, got[j].Norm, id)
			}
		}
	}
}

func TestMultiKeywordSecondHitAndCaseSensitivity(t *testing.T) {
	const src = `
		norm {
			id = "color",
			keywords = {"NSColor", "UIColor"},
			check = function(file)
				file:report { node = file:exprs("member")[1], message = "matched" }
			end
		}`
	pad := strings.Repeat(" ", 1024)
	files := []*File{
		parse("second.swift", "UIColor.red"),
		parse("lower.swift", "uicolor.red"),
		parse("first.swift", "NSColor.blue"),
		parse("second_long.swift", pad+"UIColor.red"),
		parse("lower_long.swift", pad+"uicolor.red"),
	}
	if err := run(map[string]string{"check": src}, []string{"check"}, files); err != nil {
		t.Fatal(err)
	}
	wantCount := []int{1, 0, 1, 1, 0}
	for i, want := range wantCount {
		if len(files[i].findings) != want {
			t.Fatalf("%s: got %d findings (%v), want %d", files[i].Path, len(files[i].findings), files[i].findings, want)
		}
	}
}
