package oboro

import "unsafe"

var (
	_ [unsafe.Sizeof(Value{})]byte     = [unsafe.Sizeof(rawValue{})]byte{}
	_ [unsafe.Sizeof(Value{})]byte     = [unsafe.Sizeof(plainValue{})]byte{}
	_ [unsafe.Offsetof(Value{}.p)]byte = [unsafe.Offsetof(rawValue{}.p)]byte{}
	_ [unsafe.Offsetof(Value{}.n)]byte = [unsafe.Offsetof(rawValue{}.n)]byte{}
	_ [unsafe.Offsetof(Value{}.p)]byte = [unsafe.Offsetof(plainValue{}.p)]byte{}
	_ [unsafe.Offsetof(Value{}.n)]byte = [unsafe.Offsetof(plainValue{}.n)]byte{}

	_ [0]byte = [unsafe.Offsetof(hdr{}.kind)]byte{}
	_ [0]byte = [unsafe.Offsetof(strObj{}.hdr)]byte{}
	_ [0]byte = [unsafe.Offsetof(Table{}.hdr)]byte{}
	_ [0]byte = [unsafe.Offsetof(closure{}.hdr)]byte{}
	_ [0]byte = [unsafe.Offsetof(goFunc{}.hdr)]byte{}
	_ [0]byte = [unsafe.Offsetof(userdata{}.hdr)]byte{}
	_ [0]byte = [unsafe.Offsetof(Thread{}.hdr)]byte{}

	_ [0]byte = [unsafe.Offsetof(gmatchIter{}.goFunc)]byte{}

	_ [unsafe.Sizeof(userdata{})]byte = [unsafe.Offsetof(udN[[1]Value]{}.uv)]byte{}

	_ [unsafe.Sizeof([]frame{})]byte = [unsafe.Sizeof(sliceHeader{})]byte{}
)
