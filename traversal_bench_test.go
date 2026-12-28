package oboro

import (
	"fmt"
	"strings"
	"testing"

	"github.com/corrupt952/oboro/internal/syntax"
)

func BenchmarkForwardGotos(b *testing.B) {
	for _, n := range []int{1000, 2000, 4000, 8000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var src strings.Builder
			for i := range n {
				fmt.Fprintf(&src, "goto L%d\n", i)
			}
			for i := range n {
				fmt.Fprintf(&src, "::L%d:: x=1\n", i)
			}
			s := src.String()
			for b.Loop() {
				tree, err := syntax.Parse("=gotos", s)
				if err != nil {
					b.Fatal(err)
				}
				tree.Free()
			}
		})
	}
}

type traversalNode struct {
	Next *traversalNode
	N    int
}

func BenchmarkRefTraversal(b *testing.B) {
	for _, n := range []int{64, 128, 256, 512} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var root *traversalNode
			for range n {
				root = &traversalNode{Next: root, N: 1}
			}
			g := New(WithLibs(0))
			defer g.Close()
			if err := g.SetRef("root", root); err != nil {
				b.Fatal(err)
			}
			fn, err := g.Load("local cur=root local sum=0 while cur do sum=sum+cur.n cur=cur.next end return sum", "=list")
			if err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				v, err := fn.Call()
				if err != nil || len(v) != 1 || v[0] != mkInt(int64(n)) {
					b.Fatal(v, err)
				}
			}
		})
	}
}
