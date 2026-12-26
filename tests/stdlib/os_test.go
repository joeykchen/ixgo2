package stdlib_test

import (
	"os"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestProcessStateIsPerInstance(t *testing.T) {
	const key = "IXGO2_ENV_TEST"
	t.Setenv(key, "host")
	p := ixgotest.Compile(t, `import "os"
	const key = "IXGO2_ENV_TEST"
	func fresh() bool {
		_, ok := os.LookupEnv(key)
		return len(os.Args) == 1 && os.Args[0] == "main" &&
			!ok && os.Getenv(key) == "" && len(os.Environ()) == 0
	}
	func mutate() {
		os.Args[0] = "script"
		os.Setenv(key, "private")
	}
	func changed() bool {
		return os.Args[0] == "script" && os.Getenv(key) == "private"
	}`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		env := map[string]string{}
		a, err := program.Instantiate(x.InstanceConfig{Env: env})
		if err != nil {
			t.Fatal(err)
		}
		env[key] = "later"
		if err := a.RunInit(); err != nil {
			t.Fatal(err)
		}
		if !ixgotest.Invoke(t, a, "fresh").Bool() {
			t.Fatal("script observed host changes after Instantiate")
		}
		ixgotest.Invoke(t, a, "mutate")
		if env[key] != "later" {
			t.Fatal("script modified supplied environment")
		}
		if !ixgotest.Run(t, program, "fresh").Bool() || !ixgotest.Invoke(t, a, "changed").Bool() {
			t.Fatal("arguments or environment leaked across instances")
		}
	}
	if os.Getenv(key) != "host" {
		t.Fatal("script modified the host environment")
	}
}

func TestEnvironment(t *testing.T) {
	p := ixgotest.Compile(t, `import "os"
	func run() string {
		if os.Setenv("A", "") != nil { return "empty value" }
		if v, ok := os.LookupEnv("A"); !ok || v != "" { return "present but empty" }
		if os.Setenv("A", "a=b") != nil { return "overwrite" }
		if os.Setenv("", "x") == nil || os.Setenv("A=B", "x") == nil ||
			os.Setenv("A\x00", "x") == nil || os.Setenv("A", "x\x00") == nil {
			return "invalid input"
		}
		env := os.Environ()
		if len(env) != 1 || env[0] != "A=a=b" { return "snapshot" }
		env[0] = "A=changed"
		if os.Getenv("A") != "a=b" { return "aliased environment" }
		if os.Unsetenv("A") != nil || os.Unsetenv("A") != nil { return "unset" }
		if _, ok := os.LookupEnv("A"); ok { return "still set" }
		done := make(chan bool)
		go func() { os.Setenv("A", "1"); close(done) }()
		os.Setenv("B", "2")
		<-done
		if len(os.Environ()) != 2 || os.Getenv("B") != "2" { return "shared state" }
		os.Clearenv()
		if len(os.Environ()) != 0 || os.Getenv("B") != "" { return "clear" }
		return "ok"
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, "ok")
}

func TestInitialProcessState(t *testing.T) {
	p := ixgotest.Compile(t, `import "os"
 var started = os.Args[0]+"/"+os.Args[1]+"/"+os.Getenv("K")
 func run() string {
    s:=started + ":" + os.Args[1] + "/" + os.Getenv("K")
    os.Args[1]="updated"
    os.Clearenv()
    return s
 }`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		cfg := x.InstanceConfig{Args: []string{"app", "one"}, Env: map[string]string{"K": "two"}}
		a, err := program.Instantiate(cfg)
		if err != nil {
			t.Fatal(err)
		}
		b, err := program.NewWithConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, b, "run").Text(); got != "app/one/two:one/two" || cfg.Args[1] != "one" || cfg.Env["K"] != "two" {
			t.Fatal(got, cfg)
		}
		cfg.Args[1] = "host"
		cfg.Env["K"] = "host"
		if err := a.RunInit(); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"app/one/two:one/two", "app/one/two:updated/"} {
			if got := ixgotest.Invoke(t, a, "run").Text(); got != want {
				t.Fatal(got)
			}
		}
	}
}

func TestProcessConfigValidation(t *testing.T) {
	p := ixgotest.Compile(t, `import "os"; func run()bool{return os.Args!=nil && len(os.Args)==0}`, nil)
	for _, env := range []map[string]string{{"": "v"}, {"a=b": "v"}, {"a\x00": "v"}, {"a": "b\x00"}} {
		if i, err := p.Instantiate(x.InstanceConfig{Env: env}); err == nil || i != nil {
			t.Fatal(env, i, err)
		}
	}
	i, err := p.NewWithConfig(x.InstanceConfig{Args: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if !ixgotest.Invoke(t, i, "run").Bool() {
		t.Fatal("empty args replaced by default")
	}
}

func TestLookupEnvFallback(t *testing.T) {
	p := ixgotest.Compile(t, `import "os"
var start = os.Getenv("name")
func read() string {
	if v, ok := os.LookupEnv("missing"); ok || v != "" { return "missing" }
	if v, ok := os.LookupEnv("empty"); !ok || v != "" { return "empty" }
	if len(os.Environ()) != 1 || os.Getenv("private") != "" { return "shadow" }
	os.Setenv("name", "local")
	if os.Getenv("name") != "local" { return "write" }
	os.Unsetenv("name")
	value, ok := os.LookupEnv("name")
	if !ok { return "unset" }
	os.Clearenv()
	return start+"/"+value+"/"+os.Getenv("private")
}
`, nil)
	for _, code := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		name := "init"
		var calls []string
		cfg := x.InstanceConfig{
			Env: map[string]string{"private": ""},
			LookupEnv: func(k string) (string, bool) {
				calls = append(calls, k)
				switch k {
				case "name":
					return name, true
				case "private":
					return "fallback", true
				case "empty":
					return "", true
				}
				return "unused", false
			},
		}
		a, err := code.NewWithConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		name = "live"
		if got := ixgotest.Invoke(t, a, "read").Text(); got != "init/live/fallback" {
			t.Fatalf("read: %q", got)
		}
		if !slices.Equal(calls, []string{"name", "missing", "empty", "name", "private"}) || len(cfg.Env) != 1 {
			t.Fatalf("lookup order or environment changed: %v %v", calls, cfg.Env)
		}
	}
}

func TestLookupEnvWithoutMap(t *testing.T) {
	p := ixgotest.Compile(t, `import "os"; func read() string {return os.Getenv("key")}`, nil)
	cfg := x.InstanceConfig{LookupEnv: func(string) (string, bool) { return "live", true }}
	for _, code := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i, err := code.NewWithConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, i, "read").Text(); got != "live" {
			t.Error(got)
		}
		if got := ixgotest.Run(t, code, "read").Text(); got != "" {
			t.Error(got)
		}
	}
}

func TestInstanceGetenv(t *testing.T) {
	const src = `import "os"
var get=os.Getenv
var started=get("name")
func Read() string {
	os.Setenv("name","private")
	v,_:=os.LookupEnv("name")
	return started+"/"+os.Getenv("name")+"/"+get("name")+"/"+v
}`
	cfg := x.InstanceConfig{Getenv: func(key string) string { return "override" }, LookupEnv: func(key string) (string, bool) { return "fallback", true }}
	external := x.Bindings{"os.Getenv": func(string) string { return "external" }}
	for _, binding := range []x.Bindings{nil, external} {
		p := ixgotest.Compile(t, src, binding)
		data, err := x.MarshalEntryPoints(p, "Read")
		if err != nil {
			t.Fatal(err)
		}
		host := x.PublicationHost{Bindings: binding, Entries: []string{"Read"}}
		_, m, err := host.Inspect(data)
		if err != nil {
			t.Fatal(err)
		}
		if (len(m.Imports) == 0) != (binding == nil) {
			t.Fatalf("unexpected Getenv imports: %v", m.Imports)
		}
		check := func(p *x.Program, c x.InstanceConfig, want string) {
			t.Helper()
			i, err := p.NewWithConfig(c)
			if err != nil {
				t.Fatal(err)
			}
			if got := ixgotest.Invoke(t, i, "Read").Text(); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
		for _, b := range []x.Bindings{nil, external} {
			// Old images used an explicit ordinary native import. The same
			// image can now use the VM environment or an explicit override.
			host.Bindings = b
			linked, err := host.Load(data, m)
			if err != nil {
				t.Fatal(err)
			}
			want := "override/override/override/private"
			if b != nil {
				want = "external/external/external/private"
			}
			if (binding == nil) == (b == nil) {
				check(p, cfg, want)
			}
			check(linked, cfg, want)
			if b == nil {
				local := cfg
				local.Getenv = nil
				check(linked, local, "fallback/private/private/private")
			}
		}
		if _, err := (x.LoadOptions{}).LoadBytecode(data, x.Bindings{"os.Getenv": func(string) int { return 1 }}); err == nil {
			t.Fatal("accepted invalid override")
		}
	}
}
