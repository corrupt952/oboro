package oboro_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/corrupt952/oboro"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func ExampleState_Set() {
	g := oboro.New()
	check(g.Set("divmod", func(a, b int) (int, int, error) {
		if b == 0 {
			return 0, 0, errors.New("division by zero")
		}
		return a / b, a % b, nil
	}))
	_, err := g.DoString(`
		print(divmod(17, 5))
		print(pcall(divmod, 1, 0))
		print(pcall(divmod, 1, "x"))
	`)
	check(err)
	// Output:
	// 3	2
	// false	division by zero
	// false	bad argument #2 to 'divmod' (number expected, got string)
}

func ExampleState_Set_module() {
	g := oboro.New()
	check(g.Set("str", map[string]any{
		"upper": strings.ToUpper,
		"split": strings.Split,
		"max":   80,
	}))
	_, err := g.DoString(`print(str.upper("abc"), #str.split("a,b,c", ","), str.max)`)
	check(err)
	// Output: ABC	3	80
}

func ExampleGoFn() {
	g := oboro.New()
	check(g.Set("count", func(L *oboro.Thread) int {
		n := 0
		for i := 1; i <= L.NumArgs(); i++ {
			if L.Arg(i).IsNil() {
				L.Errorf("argument %d is nil", i)
			}
			n++
		}
		L.Push(n)
		L.Push([]string{"a", "b"})
		return 2
	}))
	_, err := g.DoString(`
		local n, t = count(1, 2, 3)
		print(n, #t)
		print(pcall(function() count(1, nil) end))
	`)
	check(err)
	// Output:
	// 3	2
	// false	[string "..."]:4: argument 2 is nil
}

type Account struct {
	Owner   string
	Balance int
}

func (a *Account) Deposit(n int) error {
	if n <= 0 {
		return fmt.Errorf("bad amount %d", n)
	}
	a.Balance += n
	return nil
}

func ExampleRegisterType() {
	g := oboro.New()
	check(oboro.RegisterType[Account](g, oboro.Methods{
		"is_rich": func(a *Account) bool { return a.Balance > 100 },
		"__len":   func(a *Account) int { return a.Balance },
	}))
	acc := &Account{Owner: "ann", Balance: 50}
	check(g.Set("acc", acc))
	check(g.Set("new_account", func(owner string) Account { return Account{Owner: owner} }))
	_, err := g.DoString(`
		acc:deposit(70)
		acc.owner = acc.owner:upper()
		print(acc.balance, acc:is_rich(), #acc)
		print(pcall(acc.deposit, acc, -1))
		print(select(2, pcall(function() acc.balanse = 1 end)))
		bob = new_account("bob")
	`)
	check(err)
	bob, err := oboro.Get[*Account](g, "bob")
	check(err)
	fmt.Println(acc.Owner, acc.Balance, bob.Owner)
	// Output:
	// 120	true	120
	// false	bad amount -1
	// [string "..."]:6: Account has no field 'balanse'
	// ANN 120 bob
}

type Server struct {
	Host    string
	Port    int
	Tags    []string
	Timeout time.Duration
	Env     map[string]string `lua:"environment"`
	Note    *string
}

func ExampleState_Convert() {
	g := oboro.New()
	res, err := g.DoString(`return {
		host = "example.com", tags = {"a", "b"}, timeout = "1.5s",
		environment = {LANG = "C"},
	}`)
	check(err)
	s := Server{Port: 80}
	check(g.Convert(res[0], &s))
	fmt.Println(s.Host, s.Port, s.Tags, s.Timeout, s.Env, s.Note == nil)

	_, err = oboro.Eval[Server](g, `{port = "http"}`)
	fmt.Println(err)
	// Output:
	// example.com 80 [a b] 1.5s map[LANG:C] true
	// lua: result 1: port: number expected, got string
}

func ExampleState_ToValue() {
	g := oboro.New()
	v, err := g.ToValue(Server{Host: "h", Tags: []string{"x", "y"}, Timeout: 2 * time.Second})
	check(err)
	check(g.Set("s", v))
	check(g.Set("ages", map[string]int{"ann": 30}))
	_, err = g.DoString(`print(s.host, s.tags[2], s.timeout, s.note, ages.ann)`)
	check(err)
	// Output: h	y	2.0	nil	30
}

func ExampleGet() {
	g := oboro.New()
	_, err := g.DoString(`config = {db = {ports = {1, 2, 3}}}`)
	check(err)
	ports, err := oboro.Get[[]int](g, "config.db.ports")
	fmt.Println(ports, err)
	_, err = oboro.Get[string](g, "config.db.name")
	fmt.Println(err)
	name, err := oboro.Get[*string](g, "config.db.name")
	fmt.Println(name == nil, err)
	// Output:
	// [1 2 3] <nil>
	// lua: config.db.name: string expected, got nil
	// true <nil>
}

func ExampleEval() {
	g := oboro.New()
	n, err := oboro.Eval[int](g, "6 * 7")
	fmt.Println(n, err)
	s, err := oboro.Eval[string](g, "local a, b = ...; return a .. b", "x", "y")
	fmt.Println(s, err)
	// Output:
	// 42 <nil>
	// xy <nil>
}

type NotFound struct{ Name string }

func (e *NotFound) Error() string { return e.Name + " not found" }

func ExampleError() {
	g := oboro.New()
	check(g.Set("find", func(name string) (string, error) { return "", &NotFound{name} }))
	check(g.Set("open", func() error { return fmt.Errorf("open: %w", fs.ErrNotExist) }))

	_, err := g.DoString(`
		local ok, e = pcall(find, "bob")
		print(ok, "caught: " .. e)
		error(e)
	`)
	var nf *NotFound
	fmt.Println(errors.As(err, &nf), nf.Name)

	_, err = g.DoString(`open()`)
	fmt.Println(errors.Is(err, fs.ErrNotExist), err)

	f, err := g.Load("local t = nil\nprint(t.x)", "@conf.lua")
	check(err)
	_, err = f.Call()
	var le *oboro.Error
	if errors.As(err, &le) {
		fmt.Println(le.Line(), le)
	}

	_, err = g.Load("x = = 1", "@conf.lua")
	fmt.Println(errors.Is(err, oboro.ErrSyntax), err)
	// Output:
	// false	caught: bob not found
	// true bob
	// true open: file does not exist
	// 2 conf.lua:2: attempt to index a nil value (local 't')
	// true conf.lua:1: unexpected symbol near '='
}

func ExampleState_CallContext() {
	g := oboro.New()
	f, err := g.Load("while true do pcall(function() while true do end end) end", "=loop")
	check(err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err = f.CallContext(ctx)
	fmt.Println(errors.Is(err, context.DeadlineExceeded), err)

	ctx, cancel = context.WithCancel(context.Background())
	check(g.Set("stop", cancel))
	check(g.Set("cancelled", func(ctx context.Context) bool { return ctx.Err() != nil }))
	f, err = g.Load("stop() print(cancelled()) while true do end", "=stop")
	check(err)
	_, err = f.CallContext(ctx)
	fmt.Println(errors.Is(err, context.Canceled), err)
	// Output:
	// true context deadline exceeded
	// true
	// true context canceled
}

func ExampleWithStepLimit() {
	g := oboro.New(oboro.WithStepLimit(100_000), oboro.WithMemoryLimit(8<<20))
	for _, src := range []string{
		"while true do end",
		"local t = {} for i = 1, 1e5 do t[i] = ('x'):rep(1000) .. i end",
		"return 1",
	} {
		_, err := g.DoString(src)
		switch {
		case errors.Is(err, oboro.ErrStepLimit):
			fmt.Println("steps:", err)
		case errors.Is(err, oboro.ErrMemoryLimit):
			fmt.Println("memory:", err)
		default:
			fmt.Println(err)
		}
	}
	// Output:
	// steps: [string "while true do end"]:1: step limit exceeded
	// memory: not enough memory
	// <nil>
}

func ExampleWithLibs() {
	g := oboro.New(oboro.WithLibs(oboro.LibSafe))
	_, err := g.DoString(`print(string ~= nil, os, io, require, dofile, loadfile)`)
	check(err)
	g = oboro.New(oboro.WithLibs(oboro.LibBase | oboro.LibMath))
	_, err = g.DoString(`print(math.max(1, 2), string)`)
	check(err)
	// Output:
	// true	nil	nil	nil	nil	nil
	// 2	nil
}

func ExampleGet_function() {
	g := oboro.New()
	_, err := g.DoString(`
		function area(w, h) if w < 0 then error("negative width") end return w * h, "cm2" end
	`)
	check(err)
	area, err := oboro.Get[func(w, h int) (int, string, error)](g, "area")
	check(err)
	for i := range 3 {
		n, unit, err := area(i, 10)
		fmt.Println(n, unit, err)
	}
	_, _, err = area(-1, 1)
	fmt.Println(err)
	// Output:
	// 0 cm2 <nil>
	// 10 cm2 <nil>
	// 20 cm2 <nil>
	// [string "..."]:2: negative width
}

func ExampleState_ConvertAll() {
	g := oboro.New()
	res, err := g.DoString(`return "ann", 30, {"x", "y"}`)
	check(err)
	var (
		name string
		age  int
		tags []string
	)
	check(g.ConvertAll(res, &name, &age, &tags))
	fmt.Println(name, age, tags)
	// Output: ann 30 [x y]
}

func ExampleCoroutine() {
	g := oboro.New()
	f, err := g.Load(`
		local n = ...
		while n > 0 do n = n - coroutine.yield(n) end
		return "end"
	`, "=countdown")
	check(err)
	co, err := g.NewCoroutine(f)
	check(err)
	for arg := 5; !co.Done(); arg = 2 {
		out, err := co.Resume(arg)
		check(err)
		fmt.Println(out[0], co.Status())
	}
	_, err = co.Resume()
	fmt.Println(err)
	// Output:
	// 5 suspended
	// 3 suspended
	// 1 suspended
	// end dead
	// cannot resume dead coroutine
}

func Example_plugin() {
	type File struct {
		Path  string
		Lines []string
	}
	type Violation struct {
		Line    int
		Message string
		Level   string
	}
	type Rule struct {
		Name  string
		Check func(File) ([]Violation, error)
	}
	const src = `
		return {
			name = "no-todo",
			check = function(file)
				local out = {}
				for i, l in ipairs(file.lines) do
					if l:find("TODO", 1, true) then
						out[#out + 1] = {line = i, message = file.path .. ": TODO remains"}
					end
				end
				return out
			end,
		}`
	g := oboro.New(oboro.WithLibs(oboro.LibSafe), oboro.WithTimeout(time.Second), oboro.WithMemoryLimit(64<<20))
	f, err := g.Load(src, "@rules/no_todo.lua")
	check(err)
	rule, err := oboro.Call1[Rule](g, f)
	check(err)
	vs, err := rule.Check(File{"a.go", []string{"package a", "// TODO: x", ""}})
	check(err)
	for _, v := range vs {
		fmt.Printf("%s:%d %s\n", rule.Name, v.Line, v.Message)
	}
	// Output: no-todo:2 a.go: TODO remains
}

func ExampleCall1() {
	g := oboro.New()
	_, err := g.DoString(`hooks = {on_save = function(path) return "saved " .. path end}`)
	check(err)
	s, err := oboro.Call1[string](g, "hooks.on_save", "a.txt")
	fmt.Println(s, err)
	_, err = g.Call("hooks.on_load")
	fmt.Println(err)
	// Output:
	// saved a.txt <nil>
	// lua: function "hooks.on_load" is not defined
}

func ExampleState_ConvertStrict() {
	type DB struct {
		Host string
		Port int
	}
	type Config struct {
		Name string
		DB   []DB
	}
	g := oboro.New()
	v, err := oboro.Eval[oboro.Value](g, `{name = "x", db = {{host = "a", prot = 1}}}`)
	check(err)
	var c Config
	fmt.Println(g.Convert(v, &c))
	fmt.Println(g.ConvertStrict(v, &c))

	check(g.Set("config", v))
	_, err = oboro.GetStrict[Config](g, "config")
	fmt.Println(err)
	// Output:
	// <nil>
	// lua: db[1].prot: unknown field (did you mean "port"?)
	// lua: config.db[1].prot: unknown field (did you mean "port"?)
}

func ExampleState_ConvertStrict_tag() {
	type Options struct {
		_       struct{} `lua:",strict"`
		Timeout int
	}
	g := oboro.New()
	check(g.Set("fetch", func(url string, o *Options) {}))
	_, err := g.DoString(`fetch("u", {timeout = 1}) fetch("u", {tiemout = 1})`)
	fmt.Println(err.(*oboro.Error).Value)
	// Output: [string "fetch("u", {timeout = 1}) fetch("u", {tiemout..."]:1: bad argument #2 to 'fetch' (tiemout: unknown field (did you mean "timeout"?))
}

func ExampleState_SetIn() {
	g := oboro.New()
	t := g.NewTable()
	fmt.Println(t.Set("hi", func() {}))
	check(g.SetIn(t, "hi", func() { fmt.Println("hi") }))
	check(g.Set("t", t))
	_, err := g.DoString(`t.hi()`)
	check(err)
	// Output:
	// lua: a table alone cannot hold a Go func(); use g.SetIn(t, key, value) instead of t.Set(key, value)
	// hi
}

func ExampleState_LoadNamed() {
	g := oboro.New()
	_, err := g.LoadNamed("x = = 1", "rule.lua")
	fmt.Println(err)
	_, err = g.Load("x = = 1", "rule.lua")
	fmt.Println(err)
	// Output:
	// rule.lua:1: unexpected symbol near '='
	// [string "rule.lua"]:1: unexpected symbol near '='
}

func ExampleState_SetHook() {
	g := oboro.New()
	f, err := g.LoadNamed("local x = 1\nx = x + 1\nerror('no')\n", "a.lua")
	check(err)
	g.SetHook(oboro.HookLine, 0, func(h oboro.HookInfo) error {
		fmt.Printf("%s:%d\n", h.Source, h.Line)
		if h.Line == 3 {
			return errors.New("stopped by hook")
		}
		return nil
	})
	_, err = f.Call()
	fmt.Println(err)
	g.RemoveHook()
	// Output:
	// a.lua:1
	// a.lua:2
	// a.lua:3
	// stopped by hook
}

func ExampleState_SetRef() {
	type Item struct {
		Name string
		Tags []string
	}
	type Order struct {
		Items []Item
		Stock map[string]int
	}
	o := Order{Items: []Item{{Name: "pen"}}}
	g := oboro.New()
	check(g.SetRef("order", &o))
	_, err := g.DoString(`
		order.items[1].name = "ink"
		table.insert(order.items, {name = "cap"})
		table.insert(order.items[2].tags, "red")
		order.stock.ink = 3
		print(#order.items, order.items[2].tags[1])`)
	check(err)
	check(g.Flush())
	fmt.Println(o)
	// Output:
	// 2	red
	// {[{ink []} {cap [red]}] map[ink:3]}
}

func ExampleState_Scope() {
	type Request struct{ Path string }
	g := oboro.New()
	req := &Request{Path: "/a"}
	check(g.Scope(func(s *oboro.Scope) error {
		check(s.Set("req", req))
		check(s.Set("log", func(m string) { fmt.Println("log:", m) }))
		_, err := g.DoString(`log(req.path) req.path = "/b"`)
		return err
	}))
	fmt.Println(req.Path)
	for _, src := range []string{"return req.path", "log('x')"} {
		_, err := g.DoString(src)
		fmt.Println(err)
	}
	// Output:
	// log: /a
	// /b
	// [string "return req.path"]:1: reference used after its scope ended
	// [string "log('x')"]:1: function used after its scope ended
}
