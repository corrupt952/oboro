package txtar

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	in := &Archive{
		Comment: []byte("header comment\n"),
		Files: []File{
			{Name: "a.lua", Data: []byte("print(1)\n")},
			{Name: "out", Data: []byte("1\n")},
			{Name: "empty", Data: nil},
		},
	}
	raw := Format(in)
	got := Parse(raw)
	if !bytes.Equal(got.Comment, in.Comment) {
		t.Fatalf("comment: got %q want %q", got.Comment, in.Comment)
	}
	if len(got.Files) != len(in.Files) {
		t.Fatalf("files: got %d want %d", len(got.Files), len(in.Files))
	}
	for i := range in.Files {
		if got.Files[i].Name != in.Files[i].Name || !bytes.Equal(got.Files[i].Data, in.Files[i].Data) {
			t.Fatalf("file %d: got %+v want %+v", i, got.Files[i], in.Files[i])
		}
	}
}

func TestEncodeDecodeSpecialBytes(t *testing.T) {
	cases := []struct {
		name  string
		data  []byte
		isHex bool
	}{
		{"plain", []byte("hello\nworld\n"), false},
		{"empty", []byte{}, false},
		{"no_nl", []byte("no newline"), true},
		{"non_utf8", []byte{0xc8, '\n'}, true},
		{"nul", []byte("a\x00b\n"), true},
		{"cr", []byte("a\r\n"), true},
		{"marker", []byte("-- fake --\n"), true},
	}
	for _, tc := range cases {
		f := EncodeFile("out", tc.data)
		if gotHex := f.Name == "out.hex"; gotHex != tc.isHex {
			t.Fatalf("%s: name=%q wantHex=%v", tc.name, f.Name, tc.isHex)
		}
		ar := Parse(Format(&Archive{Files: []File{f}}))
		got, ok, err := DecodeFile(ar, "out")
		if err != nil || !ok || !bytes.Equal(got, tc.data) {
			t.Fatalf("%s: got (%x, %v, %v) want %x", tc.name, got, ok, err, tc.data)
		}
	}
}

func TestParseCRLFAndInvalidHex(t *testing.T) {
	ar := Parse([]byte("-- a.txt --\r\nhi\n"))
	if len(ar.Files) != 1 || ar.Files[0].Name != "a.txt" || string(ar.Files[0].Data) != "hi\n" {
		t.Fatalf("unexpected parse: %+v", ar.Files)
	}
	bad := Parse([]byte("-- out.hex --\nzz\n"))
	if _, ok, err := DecodeFile(bad, "out"); !ok || err == nil {
		t.Fatalf("expected hex decode error, got ok=%v err=%v", ok, err)
	}
	if _, ok, err := DecodeFile(ar, "missing"); ok || err != nil {
		t.Fatalf("expected missing, got ok=%v err=%v", ok, err)
	}
	if _, err := ParseFile(filepath.Join(t.TempDir(), "nope.txtar")); err == nil {
		t.Fatal("expected missing file error")
	}
	p := filepath.Join(t.TempDir(), "ok.txtar")
	if err := os.WriteFile(p, []byte("-- x --\nok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pf, err := ParseFile(p)
	if err != nil || len(pf.Files) != 1 || string(pf.Files[0].Data) != "ok\n" {
		t.Fatalf("ParseFile: %v %+v", err, pf)
	}
}
