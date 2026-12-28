// Package txtar reads and writes text archive files for tests.
package txtar

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

type Archive struct {
	Comment []byte
	Files   []File
}

type File struct {
	Name string
	Data []byte
}

func ParseFile(path string) (*Archive, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data), nil
}

func Parse(data []byte) *Archive {
	a := new(Archive)
	var name string
	a.Comment, name, data = findMarker(data)
	for name != "" {
		f := File{Name: name}
		f.Data, name, data = findMarker(data)
		a.Files = append(a.Files, f)
	}
	return a
}

func Format(a *Archive) []byte {
	var buf bytes.Buffer
	buf.Write(fixNL(a.Comment))
	for _, f := range a.Files {
		fmt.Fprintf(&buf, "-- %s --\n", f.Name)
		buf.Write(fixNL(f.Data))
	}
	return buf.Bytes()
}

func EncodeFile(name string, data []byte) File {
	if isPlainText(data) {
		return File{Name: name, Data: append([]byte(nil), data...)}
	}
	var buf bytes.Buffer
	dst := make([]byte, hex.EncodedLen(len(data)))
	hex.Encode(dst, data)
	for len(dst) > 0 {
		n := min(len(dst), 64)
		buf.Write(dst[:n])
		buf.WriteByte('\n')
		dst = dst[n:]
	}
	return File{Name: name + ".hex", Data: buf.Bytes()}
}

func DecodeFile(a *Archive, name string) ([]byte, bool, error) {
	hexName := name + ".hex"
	for _, f := range a.Files {
		switch f.Name {
		case name:
			return f.Data, true, nil
		case hexName:
			raw := bytes.Map(func(r rune) rune {
				if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
					return -1
				}
				return r
			}, f.Data)
			out := make([]byte, hex.DecodedLen(len(raw)))
			n, err := hex.Decode(out, raw)
			if err != nil {
				return nil, true, fmt.Errorf("txtar: decode %s: %w", hexName, err)
			}
			return out[:n], true, nil
		}
	}
	return nil, false, nil
}

func isPlainText(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	if data[len(data)-1] != '\n' || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || bytes.IndexByte(data, '\r') >= 0 {
		return false
	}
	for line := range bytes.SplitSeq(data[:len(data)-1], []byte{'\n'}) {
		if _, ok := parseMarker(line); ok {
			return false
		}
	}
	return true
}

func findMarker(data []byte) (before []byte, name string, after []byte) {
	i := 0
	for i < len(data) {
		lineStart := i
		nl := bytes.IndexByte(data[i:], '\n')
		var line []byte
		if nl < 0 {
			line = data[i:]
			i = len(data)
		} else {
			line = data[i : i+nl]
			i += nl + 1
		}
		if n, ok := parseMarker(line); ok {
			return data[:lineStart], n, data[i:]
		}
	}
	return data, "", nil
}

func parseMarker(line []byte) (string, bool) {
	line = bytes.TrimSuffix(line, []byte{'\r'})
	if !bytes.HasPrefix(line, []byte("-- ")) || !bytes.HasSuffix(line, []byte(" --")) || len(line) <= 6 {
		return "", false
	}
	name := strings.TrimSpace(string(line[3 : len(line)-3]))
	if name == "" {
		return "", false
	}
	return name, true
}

func fixNL(data []byte) []byte {
	if len(data) == 0 || data[len(data)-1] == '\n' {
		return data
	}
	out := make([]byte, len(data)+1)
	copy(out, data)
	out[len(data)] = '\n'
	return out
}
