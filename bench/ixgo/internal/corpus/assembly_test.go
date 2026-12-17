package corpus

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestAssemblyIsAtomic(t *testing.T) {
	const body = `package p
func BenchmarkGenericUnsafeLayoutLoad(){
    for _, size:=range []int{1,2} {
        text:="package main; type X int;"
        for j:=0;j<size;j++ {text+=fmt.Sprintf("func f%d(){};",j)}
        _, _ = ctx.LoadInterp("example.go",text)
    }
}`
	for _, tc := range []struct {
		from, to string
		valid    bool
	}{
		{"", "", true},
		{"j++", "j--", false},
		{"1,2", "1,4096", false},
		{"%d", "%02d", false},
		{",text)", ",different)", false},
		{"_, _ = ctx", "if false { _, _ = ctx.LoadInterp(\"x.go\",text)}; _, _ = ctx", false},
	} {
		data := strings.Replace(body, tc.from, tc.to, 1)
		report, err := Scan(fstest.MapFS{"context_test.go": {Data: []byte(data)}})
		if err != nil || len(report.Scripts) != 1 {
			t.Fatalf("%s: %v %v", tc.from, err, report)
		}
		s := report.Scripts[0]
		if s.Source != "package main; type X int;" || !tc.valid && len(s.Assembly) > 0 ||
			tc.valid && (len(s.Assembly) != 2 || s.Assembly[1].Source != s.Source+"func f0(){};func f1(){};") {
			t.Errorf("%s: %+v", tc.from, s)
		}
	}
}
