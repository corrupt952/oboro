package syntax

import (
	"math/bits"
	"math/rand/v2"
)

const strEnv StrID = 1

type interner struct {
	strings     []string
	table       []internSlot
	used        int
	stringBytes int64
}

type internSlot struct {
	hash uint32
	ref  uint32
}

const internReserved = 1 << 31

const (
	hashK0 = 0x9e3779b97f4a7c15
	hashK1 = 0xd6e8feb86659fd93
)

var (
	hashSeed      = rand.Uint64()
	reservedSlots = makeReservedSlots()
)

func makeReservedSlots() (r [tWhile - tAnd + 1]internSlot) {
	for i := range r {
		t := tAnd + token(i)
		r[i] = internSlot{hashString(tokenText[t]), internReserved | uint32(t)}
	}
	return r
}

func (in *interner) init(sizeHint int) {
	sizeHint = min(max(sizeHint, 32), 1<<16)
	in.strings = atLeast(in.strings[:0], sizeHint)
	size := 1 << bits.Len(uint(sizeHint+len(reservedSlots))*3/2)
	if cap(in.table) >= size {
		in.table = in.table[:size]
		clear(in.table)
	} else {
		in.table = make([]internSlot, size)
	}
	in.used = len(reservedSlots)
	in.stringBytes = 0
	for _, s := range reservedSlots {
		in.place(s)
	}
	in.add("")
	in.add("_ENV")
}

func (in *interner) rebuild(size int) {
	old := in.table
	in.table = make([]internSlot, size)
	in.used = len(reservedSlots) + len(in.strings)
	for _, s := range reservedSlots {
		in.place(s)
	}
	for _, s := range old {
		if s.ref != 0 && s.ref&internReserved == 0 {
			in.place(s)
		}
	}
}

func (in *interner) place(s internSlot) {
	mask := uint32(len(in.table) - 1)
	i := s.hash & mask
	for in.table[i].ref != 0 {
		i = (i + 1) & mask
	}
	in.table[i] = s
}

func (in *interner) add(s string) StrID {
	h := hashString(s)
	table := in.table
	mask := uint32(len(table) - 1)
	for i := h & mask; ; i = (i + 1) & mask {
		e := table[i&uint32(len(table)-1)]
		if e.ref == 0 {
			return in.insert(i, h, s)
		}
		if e.hash == h && e.ref&internReserved == 0 && in.strings[e.ref-1] == s {
			return StrID(e.ref - 1)
		}
	}
}

func (in *interner) addName(s string) (StrID, token) {
	h := hashString(s)
	table := in.table
	mask := uint32(len(table) - 1)
	for i := h & mask; ; i = (i + 1) & mask {
		e := table[i&uint32(len(table)-1)]
		if e.ref == 0 {
			return in.insert(i, h, s), tName
		}
		if e.hash != h {
			continue
		}
		if e.ref&internReserved != 0 {
			if t := token(e.ref); tokenText[t] == s {
				return 0, t
			}
		} else if in.strings[e.ref-1] == s {
			return StrID(e.ref - 1), tName
		}
	}
}

func (in *interner) insert(i, h uint32, s string) StrID {
	id := uint32(len(in.strings))
	in.strings = append(in.strings, s)
	in.stringBytes += int64(len(s))
	in.table[i] = internSlot{h, id + 1}
	in.used++
	if in.used*4 > len(in.table)*3 {
		in.rebuild(len(in.table) * 2)
	}
	return StrID(id)
}

func hashString(s string) uint32 {
	h := hashSeed ^ uint64(len(s))*hashK1
	for len(s) > 16 {
		h = hashMix(load64(s)^h, load64(s[8:])^hashK1)
		s = s[16:]
	}
	var a, b uint64
	switch {
	case len(s) >= 8:
		a, b = load64(s), load64(s[len(s)-8:])
	case len(s) >= 4:
		a, b = load32(s), load32(s[len(s)-4:])
	case len(s) > 0:
		a = uint64(s[0]) | uint64(s[len(s)>>1])<<8 | uint64(s[len(s)-1])<<16
	}
	h = hashMix(a^h, b^hashK0)
	return uint32(h ^ h>>32)
}

func hashMix(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	return hi ^ lo
}

func load64(s string) uint64 {
	_ = s[7]
	return uint64(s[0]) | uint64(s[1])<<8 | uint64(s[2])<<16 | uint64(s[3])<<24 |
		uint64(s[4])<<32 | uint64(s[5])<<40 | uint64(s[6])<<48 | uint64(s[7])<<56
}

func load32(s string) uint64 {
	_ = s[3]
	return uint64(uint32(s[0]) | uint32(s[1])<<8 | uint32(s[2])<<16 | uint32(s[3])<<24)
}
