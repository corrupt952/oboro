package oboro

func openCoroutine(L *Thread) { L.setGlobal("coroutine", mkTable(copyLib(shared().coroutine))) }

func coroutineLib(L *Thread) *Table {
	return L.newLib([]libFn{
		{"create", coCreate},
		{"resume", goResume},
		{"yield", goYield},
		{"wrap", coWrap},
		{"status", coStatus},
		{"isyieldable", coIsYieldable},
		{"running", coRunning},
		{"close", goCoClose},
	})
}

func coNew(L *Thread) *Thread {
	f := L.arg(1)
	if k := f.kind(); k != KLuaFn && k != KGoFn {
		L.typeError(1, "function")
	}
	return newThread(L, f)
}

func coCreate(L *Thread) int {
	L.push(mkThread(coNew(L)))
	return 1
}

func coWrap(L *Thread) int {
	L.g.noteAlloc(goFuncBytes + int64(valueSize))
	L.push(mkGoFn("wrap", goWrapCall, mkThread(coNew(L))))
	return 1
}

func coArg(L *Thread) *Thread {
	v := L.arg(1)
	if v.kind() != KThread {
		L.typeError(1, "thread")
	}
	return v.thr()
}

var coStatusNames = [...]Value{
	tsSuspended: mkStr("suspended"),
	tsRunning:   mkStr("running"),
	tsNormal:    mkStr("normal"),
	tsDead:      mkStr("dead"),
}

func coStatus(L *Thread) int {
	co := coArg(L)
	s := co.status
	if co == L {
		s = tsRunning
	}
	L.push(coStatusNames[s])
	return 1
}

func coIsYieldable(L *Thread) int {
	co := L
	if L.nargs() > 0 {
		co = coArg(L)
	}
	L.push(mkBool(coYieldable(co)))
	return 1
}

func coYieldable(co *Thread) bool {
	return co != co.g.main && (co.status == tsDead || co.status == tsSuspended || co.yieldable())
}

func coRunning(L *Thread) int {
	L.push(mkThread(L))
	L.push(mkBool(L == L.g.main))
	return 2
}
