//go:build !js && !wasip1

package main

import (
	"os"
	"strings"
	"testing"
)

func TestInstanceHostFunctions(t *testing.T) {
	files := exitFiles()
	files["rules.go"] += "//ixgo:instance os.Getenv strings.Cut example.org/host/config.Read\n"
	files["config/config.go"] = `package config
func Read(string) string { panic("must not call host") }
func Write(string) {}
`
	files["host_test.go"] = `package host

import (
 "os"
 "testing"
 rt "example.org/host/runtime"
 x "github.com/joeykchen/ixgo2/runtime"
)

func TestInstances(t *testing.T) {
 t.Setenv("LOCAL_ONLY","secret")
 h:=NewHost()
 if h.Bindings["example.org/host/config.Write"]!=nil {t.Fatal("unexpected sibling binding")}
 p,err:=h.Compile(map[string][]byte{"main.xgo":[]byte("package main\nimport (\"os\"; \"example.org/host/config\")\nfunc Run() string {return os.Getenv(\"LOCAL_ONLY\")+config.Read(\"name\")}\n")})
 if err!=nil{t.Fatal(err)}
 data,err:=x.MarshalEntryPoints(p,"Run")
 if err!=nil{t.Fatal(err)}
 if err=os.WriteFile("ledger.ixb",data,0600);err!=nil{t.Fatal(err)}
 host:=x.PublicationHost{Bindings:rt.Bindings(), Contracts:rt.BindingContracts(), Entries:[]string{"Run"}}
 q,m,err:=host.Inspect(data)
 if err!=nil{t.Fatal(err)}
 if len(m.Imports)!=2{t.Fatal(m.Imports)}
 for _,dep:=range m.Imports{
   if dep.Mode!="native"||dep.Contract!=""{t.Fatal(dep)}
 }
 for _,code:=range []*x.Program{p,q} {
   i,err:=code.New()
   if err!=nil{t.Fatal(err)}
   if v,e:=i.CallOnce("Run"); e!=nil||v.Text()!="" {t.Fatal(v,e)}
   if err:=rt.SetGetenv(i,func(k string)string{return "ok:"+k});err!=nil{t.Fatal(err)}
   if err:=rt.SetRead(i,func(k string)string{return " "+k});err!=nil{t.Fatal(err)}
   if v,e:=i.CallOnce("Run"); e!=nil||v.Text()!="ok:LOCAL_ONLY name"{t.Fatal(v,e)}
   if err:=rt.SetGetenv(i,nil); err!=nil{t.Fatal(err)}
   if v,e:=i.CallOnce("Run"); e!=nil||v.Text()!=" name"{t.Fatal(v,e)}
 }
}
`
	files["runtime/specialized_test.go"] = `//go:build specialized

package runtime
import "testing"
func TestSpecialized(t *testing.T) {
 b:=Bindings()
 if b["os.Getenv"]==nil || b["strings.Cut"]!=nil { t.Fatal("incorrect instance binding selection") }
 if err:=SetCut(nil,nil);err!=nil{t.Fatal(err)}
}
`
	testGeneratedHost(t, "host -runtime -hints rules.go", files)
}

func TestInstanceFunctionErrors(t *testing.T) {
	files := exitFiles()
	files["go.mod"] = "module example.org/host\n\ngo 1.26.0\n"
	dir := testModule(t, files)
	t.Chdir(dir)
	cmd := generatorCommand("host", "-pkg", "host", "-hints", "rules.go")
	for _, tc := range []struct{ rule, want string }{
		{"", "package.Function"},
		{"os", "package.Function"},
		{"os.lookup", "package.Function"},
		{"os.Args", "exported package function"},
		{"os.Missing", "exported package function"},
		{"os.Open", "direct native adapter"},
		{"os.Getenv os.Getenv", "duplicate"},
		{"path.Base path/filepath.Base", "duplicate setter"},
	} {
		if err := os.WriteFile("rules.go", []byte("package host\n//ixgo:instance "+tc.rule+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := cmd(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.rule, err)
		}
	}
}
