package oboro

import (
	"bytes"
	"errors"
	"os"
	"strings"
)

const (
	pkgLua   = "/usr/local/share/lua/5.5/"
	pkgC     = "/usr/local/lib/lua/5.5/"
	pkgPath  = pkgLua + "?.lua;" + pkgLua + "?/init.lua;" + pkgC + "?.lua;" + pkgC + "?/init.lua;./?.lua;./?/init.lua"
	pkgCPath = pkgC + "?.so;" + pkgC + "loadall.so;./?.so"
	pkgNoDL  = "dynamic libraries not enabled; check your Lua installation"
)

func openPackage(L *Thread) {
	loaded := pkgLoaded(L)
	pkg := newTable(0, 8)
	L.setFns(pkg, []libFn{{"loadlib", pkgLoadlib}, {"searchpath", pkgSearchpath}})
	pv := mkTable(pkg)
	set := func(t *Table, k string, v Value) { t.setStr(L, L.g.intern(k), v) }

	searchers := newTable(4, 0)
	for i, f := range [...]GoFn{pkgFindPreload, pkgFindLua, pkgFindC, pkgFindCRoot} {
		searchers.setInt(L, int64(i+1), mkGoFn("searcher", f, pv))
	}
	set(pkg, "searchers", mkTable(searchers))
	set(pkg, "path", mkStr(pkgEnvPath(L, "LUA_PATH", pkgPath)))
	set(pkg, "cpath", mkStr(pkgEnvPath(L, "LUA_CPATH", pkgCPath)))
	set(pkg, "config", mkStr("/\n;\n?\n!\n-\n"))
	set(pkg, "loaded", mkTable(loaded))
	set(pkg, "preload", mkTable(pkgRegTable(L, "_PRELOAD")))
	L.setGlobal("package", pv)
	L.setGlobal("require", mkGoFn("require", pkgRequire, pv))

	set(loaded, "_G", mkTable(L.g.globals))
	for _, n := range [...]string{"package", "coroutine", "table", "io", "os", "string", "math", "utf8", "debug"} {
		if v := L.g.globals.getStr(L.g.intern(n)); v.isTable() {
			set(loaded, n, v)
		}
	}
}

func pkgLoaded(L *Thread) *Table { return pkgRegTable(L, "_LOADED") }

func pkgRegTable(L *Thread, name string) *Table {
	k := L.g.intern(name)
	if v := L.g.registry.getStr(k); v.isTable() {
		return v.tab()
	}
	t := newTable(0, 8)
	L.g.registry.setStr(L, k, mkTable(t))
	return t
}

func pkgEnvPath(L *Thread, env, dflt string) string {
	if !L.g.registry.getStr(L.g.intern("LUA_NOENV")).falsy() {
		return dflt
	}
	p, ok := os.LookupEnv(env + "_5_5")
	if !ok {
		if p, ok = os.LookupEnv(env); !ok {
			return dflt
		}
	}
	pre, post, ok := strings.Cut(p, ";;")
	if !ok {
		return p
	}
	if pre != "" {
		pre += ";"
	}
	if post != "" {
		post = ";" + post
	}
	return pre + dflt + post
}

func pkgLoadlib(L *Thread) int {
	L.checkStr(1)
	L.checkStr(2)
	L.push(Nil)
	L.pushStr(pkgNoDL)
	L.pushStr("absent")
	return 3
}

func pkgSearch(L *Thread, name, path, sep, rep string) (file, msg string) {
	L.g.charge(16 * (len(name) + len(path)))
	if sep != "" {
		name = strings.ReplaceAll(name, sep, rep)
	}
	const between = "'\n\tno file '"
	var tried strings.Builder
	tried.WriteString("no file '")
	for tmpl, more := "", true; more; { // ";" inside name also becomes a separator after substitution
		tmpl, path, more = strings.Cut(path, ";")
		n := strings.Count(tmpl, "?") * len(name)
		L.g.charge(n)
		L.work(0)
		L.checkAlloc(int64(tried.Len()) + 2*int64(n))
		tmpl = strings.ReplaceAll(tmpl, "?", name)
		for rest, again := tmpl, true; again; {
			if file, rest, again = strings.Cut(rest, ";"); file == "" {
				continue
			}
			L.work(16)
			if f, err := os.Open(file); err == nil {
				f.Close()
				return file, ""
			}
		}
		tried.WriteString(strings.ReplaceAll(tmpl, ";", between))
		if more {
			tried.WriteString(between)
		}
	}
	tried.WriteByte('\'')
	return "", tried.String()
}

func pkgSearchpath(L *Thread) int {
	file, msg := pkgSearch(L, cStr(L.checkStr(1)), cStr(L.checkStr(2)), cStr(L.optStr(3, ".")), cStr(L.optStr(4, "/")))
	if msg != "" {
		L.push(Nil)
		L.pushStr(msg)
		return 2
	}
	L.pushStr(file)
	return 1
}

func pkgFind(L *Thread, name, field string) (file, msg string) {
	v := L.index(*L.upval(1), mkStrObj(L.g.intern(field)))
	if !v.isStr() && !v.isNum() {
		L.errorf("'package.%s' must be a string", field)
	}
	return pkgSearch(L, name, cStr(L.tostring(v)), ".", "/")
}

func pkgFindPreload(L *Thread) int {
	name := cStr(L.checkStr(1))
	v := L.index(mkTable(pkgRegTable(L, "_PRELOAD")), mkStr(name))
	if v.isNil() {
		L.pushStr("no field package.preload['" + name + "']")
		return 1
	}
	L.push(v)
	L.pushStr(":preload:")
	return 2
}

func pkgFindLua(L *Thread) int {
	name := cStr(L.checkStr(1))
	file, msg := pkgFind(L, name, "path")
	if msg != "" {
		L.pushStr(msg)
		return 1
	}
	cl, emsg := pkgLoadFile(L, file)
	if cl == nil {
		pkgLoadError(L, name, file, emsg)
	}
	L.push(mkLua(cl))
	L.pushStr(file)
	return 2
}

func pkgLoadError(L *Thread, name, file, msg string) {
	L.errorf("error loading module '%s' from file '%s':\n\t%s", name, file, msg)
}

func pkgLoadFile(L *Thread, file string) (*closure, string) {
	b, err := os.ReadFile(file)
	if err != nil {
		s, code := ioErrText(err)
		if code == 0 {
			s = err.Error()
		}
		return nil, "cannot read " + file + ": " + s
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if len(b) > 0 && b[0] == '#' {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i:]
			if bytes.HasPrefix(b, []byte("\n\x1b")) {
				b = b[1:]
			}
		} else {
			b = nil
		}
	}
	cl, err := L.loadChunk(string(b), "@"+file, mkTable(L.g.globals))
	if err != nil {
		var le *Error
		if errors.As(err, &le) && le.Value.isStr() {
			return nil, le.Value.str()
		}
		return nil, err.Error()
	}
	return cl, ""
}

func pkgFindC(L *Thread) int {
	name := cStr(L.checkStr(1))
	return pkgNoC(L, name, name)
}

func pkgFindCRoot(L *Thread) int {
	name := cStr(L.checkStr(1))
	root, _, ok := strings.Cut(name, ".")
	if !ok {
		return 0
	}
	return pkgNoC(L, name, root)
}

func pkgNoC(L *Thread, name, file string) int {
	path, msg := pkgFind(L, file, "cpath")
	if msg == "" {
		pkgLoadError(L, name, path, pkgNoDL)
	}
	L.pushStr(msg)
	return 1
}

func pkgRequire(L *Thread) int {
	name := cStr(L.checkStr(1))
	key := mkStr(name)
	loaded := mkTable(pkgLoaded(L))
	if v := L.index(loaded, key); !v.falsy() {
		L.push(v)
		return 1
	}
	loader, data := pkgLoader(L, name, L.arg(1))
	if r := L.call(loader, L.arg(1), data); len(r) > 0 && !r[0].isNil() {
		L.setIndex(loaded, key, r[0])
	}
	v := L.index(loaded, key)
	if v.isNil() {
		v = mkBool(true)
		L.setIndex(loaded, key, v)
	}
	L.push(v)
	L.push(data)
	return 2
}

func pkgLoader(L *Thread, name string, key Value) (loader, data Value) {
	s := L.index(*L.upval(1), mkStrObj(L.g.intern("searchers")))
	if !s.isTable() {
		L.errorf("'package.searchers' must be a table")
	}
	var msg strings.Builder
	for i := int64(1); ; i++ {
		f := s.tab().getInt(i)
		if f.isNil() {
			L.errorf("module '%s' not found:%s", name, msg.String())
		}
		r := L.call(f, key)
		if len(r) == 0 {
			continue
		}
		switch v := r[0]; {
		case v.kind() == KLuaFn || v.kind() == KGoFn:
			if len(r) > 1 {
				data = r[1]
			}
			return v, data
		case v.isStr() || v.isNum():
			s := L.tostring(v)
			L.g.charge(len(s))
			L.work(0)
			msg.WriteString("\n\t")
			msg.WriteString(s)
		}
	}
}
