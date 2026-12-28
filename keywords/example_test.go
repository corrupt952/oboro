package keywords_test

import (
	"fmt"

	"github.com/corrupt952/oboro/keywords"
)

func ExampleCompile() {
	m, err := keywords.Compile([][]string{
		{"Color", "UIColor"},
		{"TODO", "FIXME"},
		{"unsafe.Pointer"},
	})
	if err != nil {
		panic(err)
	}
	mask := m.Match("let c = UIColor.red // TODO: use token")
	for i := range 3 {
		fmt.Printf("group %d: %v\n", i, mask&(1<<i) != 0)
	}
	// Output:
	// group 0: true
	// group 1: true
	// group 2: false
}
