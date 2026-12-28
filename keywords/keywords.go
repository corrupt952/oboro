// Package keywords provides multi-pattern substring matching returning a 64-bit group mask.
package keywords

import (
	"errors"
	"slices"
	"strings"
	"sync"
)

const (
	// MaxGroups is the maximum number of keyword groups supported by a Matcher.
	MaxGroups    = 64
	minScanBytes = 16 * 1024
	minDFAWords  = 16
	maxDFAStates = 4096
)

// Matcher reports which keyword groups appear in an input string.
type Matcher struct {
	groups    [][]string
	minBytes  int
	automaton func() *dfa
}

// Compile builds a Matcher for up to MaxGroups keyword groups.
// Empty groups or groups containing "" match every input.
func Compile(groups [][]string) (*Matcher, error) {
	if len(groups) > MaxGroups {
		return nil, errors.New("keywords: at most 64 groups fit in a match mask")
	}
	m := &Matcher{groups: make([][]string, len(groups))}
	words := 0
	for i, group := range groups {
		if !slices.Contains(group, "") {
			m.groups[i] = slices.Clone(group)
			words += len(group)
		}
	}
	if words >= minDFAWords && words < maxDFAStates {
		m.minBytes = max(256, (minScanBytes+words-1)/words)
		m.automaton = sync.OnceValue(func() *dfa { return build(m.groups) })
	}
	return m, nil
}

// Match returns a bitmask with bit i set when group i matches text.
// It is safe for concurrent use by multiple goroutines.
func (m *Matcher) Match(text string) uint64 {
	if m == nil {
		return 0
	}
	if m.automaton != nil && len(text) >= m.minBytes {
		if d := m.automaton(); d != nil {
			return d.match(text)
		}
	}
	return plain(m.groups, text)
}

func plain(groups [][]string, text string) uint64 {
	var hits uint64
	for i, group := range groups {
		if len(group) == 0 {
			hits |= 1 << i
		}
		for _, word := range group {
			if strings.Contains(text, word) {
				hits |= 1 << i
				break
			}
		}
	}
	return hits
}

type dfa struct {
	column [256]int
	width  int
	next   []uint16
	out    []uint64
	all    uint64
	first  byte
	single bool
}

func build(groups [][]string) *dfa {
	d := &dfa{width: 1, all: (uint64(1) << len(groups)) - 1}
	states := 1
	for _, group := range groups {
		for _, word := range group {
			if len(word) > maxDFAStates-states {
				return nil
			}
			if states == 1 {
				d.first, d.single = word[0], true
			} else if word[0] != d.first {
				d.single = false
			}
			states += len(word)
			for i := range len(word) {
				if d.column[word[i]] == 0 {
					d.column[word[i]] = d.width
					d.width++
				}
			}
		}
	}
	d.next = make([]uint16, states*d.width)
	d.out = make([]uint64, states)
	used := 1
	for i, group := range groups {
		if len(group) == 0 {
			d.out[0] |= 1 << i
		}
		for _, word := range group {
			s := 0
			for j := range len(word) {
				edge := s*d.width + d.column[word[j]]
				if d.next[edge] == 0 {
					d.next[edge] = uint16(used)
					used++
				}
				s = int(d.next[edge])
			}
			d.out[s] |= 1 << i
		}
	}

	d.fillFallbacks(used)
	return d
}

func (d *dfa) fillFallbacks(used int) {
	fail := make([]uint16, used)
	queue := make([]uint16, 0, used)
	for _, child := range d.next[:d.width] {
		if child != 0 {
			queue = append(queue, child)
		}
	}
	for head := 0; head < len(queue); head++ {
		s := queue[head]
		row, fallback := int(s)*d.width, int(fail[s])*d.width
		d.out[s] |= d.out[fail[s]]
		for c := 1; c < d.width; c++ {
			if child := d.next[row+c]; child != 0 {
				fail[child] = d.next[fallback+c]
				queue = append(queue, child)
			} else {
				d.next[row+c] = d.next[fallback+c]
			}
		}
	}
}

func (d *dfa) match(text string) uint64 {
	hits := d.out[0]
	s := 0
	for i := 0; i < len(text) && hits != d.all; i++ {
		if d.single && s == 0 && text[i] != d.first {
			skip := strings.IndexByte(text[i:], d.first)
			if skip < 0 {
				break
			}
			i += skip
		}
		s = int(d.next[s*d.width+d.column[text[i]]])
		hits |= d.out[s]
	}
	return hits
}
