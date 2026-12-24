package stdlib_test

import (
	"os"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestProcessStateIsPerInstance(t *testing.T) {
	t.Setenv("IXGO2_ENV_TEST", "host")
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
		a := ixgotest.New(t, program)
		ixgotest.Invoke(t, a, "mutate")
		if !ixgotest.Run(t, program, "fresh").Bool() || !ixgotest.Invoke(t, a, "changed").Bool() {
			t.Fatal("arguments or environment leaked across instances")
		}
	}
	if os.Getenv("IXGO2_ENV_TEST") != "host" {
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
