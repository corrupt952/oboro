// Package sortx implements VM-independent sorting for Lua 5.5 table.sort.
package sortx

import "errors"

var ErrInvalidOrder = errors.New("invalid order function for sorting")

type Data interface {
	Less(i, j int) (bool, error)
	Swap(i, j int) error
}

func Sort(d Data, n int) error {
	if n < 2 {
		return nil
	}
	if n > MaxIndexed {
		return heapSort(d, n)
	}
	var buf [maxRun]int32
	p := buf[:]
	if n > len(buf) {
		p = make([]int32, n)
	}
	p = p[:n]
	for i := range p {
		p[i] = int32(i)
	}
	err := Func(p, func(a, b int32) (bool, error) { return d.Less(int(a), int(b)) })
	if err != nil {
		return err
	}
	return permute(d, p)
}

func Func[T any](s []T, less func(a, b T) (bool, error)) error {
	return FuncAhead(s, less, nil)
}

func FuncAhead[T any](s []T, less func(a, b T) (bool, error), soon func(a, b T)) error {
	if len(s) < 2 {
		return nil
	}
	m := merger[T]{less: less, soon: soon}
	return m.sort(s)
}
