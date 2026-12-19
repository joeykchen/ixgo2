package jsonv1_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/jsonv1"
)

func TestRoundTrip(t *testing.T) {
	const source = "package main\nimport \"encoding/json\"\ntype Row struct{ID int `json:\"key\"`}\n" + `
 type hidden struct{ value int }
 func Run()bool{
  data,e:=json.Marshal(Row{42})
  if e!=nil||string(data)!="{\"key\":42}"||!json.Valid(data){return false}
  var m map[string]int
  if json.Unmarshal(data,&m)!=nil || m["key"]!=42{return false}
  var r Row
  if json.Unmarshal(data,&r)!=nil||r.ID!=42{return false}
  _,err:=json.Marshal(hidden{3})
  return err!=nil && json.Unmarshal([]byte("invalid"),&r)!=nil
 }`
	run(t, source)
}

func run(t *testing.T, source string) {
	t.Helper()
	p, err := compiler.Compile("row.go", source, jsonv1.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	for round := range 2 {
		i, e := p.New()
		if e != nil {
			t.Fatal(e)
		}
		f, e := i.Bind("Run")
		if e != nil {
			t.Fatal(e)
		}
		f.Budget = 1
		v, e := f.Call()
		for step := 0; e == x.ErrBudget && step < 3000; step++ {
			v, e = f.Resume()
		}
		if e != nil || !v.Bool() {
			t.Fatal(v, e)
		}
		if round == 0 {
			data, e := x.MarshalBytecode(p)
			if e != nil {
				t.Fatal(e)
			}
			p, e = (x.LoadOptions{}).LoadBytecode(data, jsonv1.Bindings())
			if e != nil {
				t.Fatal(e)
			}
		}
	}
}

func TestScriptCodecs(t *testing.T) {
	run(t, `package main
	import ("encoding/json";"errors")
	type ID int
	type Row struct {Key ID}
	var seen int
	func (v ID) MarshalJSON()([]byte,error){
		for n:=0;n<5;n++{seen++}
		if v==0{return nil,errors.New("invalid")}
		if v==1{return nil,nil}
		return []byte(" 42 "),nil
	}
	func (v *ID) UnmarshalJSON(b []byte)error{*v+=40;return nil}
	type Text int
	func(Text) MarshalText()([]byte,error){return []byte("ok"),nil}
	func(v *Text) UnmarshalText(b []byte)error{*v=Text(len(b));return nil}
	func Run()bool{
		b,e:=json.Marshal(Row{2})
		if e!=nil || string(b)!="{\"Key\":42}" || seen!=5{return false}
		b,e=json.Marshal([]ID{2,3})
		if e!=nil || string(b)!="[42,42]" || seen!=15{return false}
		if _,e=json.Marshal(ID(0));e==nil{return false}
		if _,e=json.Marshal(ID(1));e==nil{return false}
		var n ID=2
		if json.Unmarshal([]byte("!"),&n)==nil||n!=2{return false}
		if json.Unmarshal([]byte("1"),&n)!=nil||n!=42{return false}
		var t Text
		b,e=json.Marshal(t)
		return e==nil&&string(b)=="\"ok\""&&json.Unmarshal(b,&t)==nil&&t==2
	}`)
}

func TestStreamAggregates(t *testing.T) {
	run(t, `package main
	import ("encoding/json";"strings";"io")
	type Row struct{N int}
	func Run()bool{
		d:=json.NewDecoder(strings.NewReader("[{\"N\":42}] {\"k\":42}"))
		var s []Row
		var m map[string]any
		if d.Decode(&s)!=nil||len(s)!=1||s[0].N!=42{return false}
		if d.Decode(&m)!=nil||m["k"]!=float64(42){return false}
		return d.Decode(&m)==io.EOF
	}`)
}

func TestInterfaceElements(t *testing.T) {
	run(t, `package main
	import "encoding/json"
	type Row struct{N int}
	func Run()bool{
		var p *Row
		b,e:=json.Marshal([]any{p,Row{1},[1]any{Row{2}},[]*Row{nil,&Row{3}}})
		if e!=nil||string(b)!="[null,{\"N\":1},[{\"N\":2}],[null,{\"N\":3}]]"{return false}
		a:=make([]any,1)
		a[0]=a
		_,e=json.Marshal(a)
		return e!=nil
	}`)
}

func TestAddressableCodecs(t *testing.T) {
	run(t, `package main
	import "encoding/json"
	type ID int
	func(i *ID) MarshalJSON()([]byte,error){return []byte("42"),nil}
	func(i *ID) UnmarshalJSON(b []byte)error{*i=42;return nil}
	func(i ID) MarshalText()([]byte,error){return []byte("word"),nil}
	type R struct { Key ID; N int }
	func Run()bool{
		b,err:=json.Marshal([]ID{1})
		if err!=nil||string(b)!="[42]"{return false}
		b,err=json.Marshal(map[ID]int{1:42})
		if err!=nil||string(b)!="{\"word\":42}"{return false}
		b,err=json.Marshal([]*R{nil})
		if err!=nil||string(b)!="[null]"{return false}
		var r R
		err=json.Unmarshal([]byte("{\"key\":1,\"N\":2}"),&r)
		return err==nil&&r.Key==42&&r.N==2
	}`)
}

func TestFormatAndEncode(t *testing.T) {
	run(t, `package main
	import ("encoding/json";"bytes";"io")
	type Text int
	func(Text) MarshalText()([]byte,error){return []byte("<&>"),nil}
	type broken struct{writes int}
	func (b *broken) Write(p []byte)(int,error){b.writes++;return 0,io.ErrShortWrite}
	func Run()bool{
		var b bytes.Buffer
		b.WriteString("head:")
		if json.Compact(&b,[]byte(" [ 1, 2 ] "))!=nil || b.String()!="head:[1,2]"{return false}
		if json.Indent(&b,[]byte("!"),""," ")==nil || b.String()!="head:[1,2]"{return false}
		b.Reset()
		json.HTMLEscape(&b,[]byte("<&>"))
		if b.String()!="\\u003c\\u0026\\u003e"{return false}
		b.Reset()
		enc:=json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("","  ")
		if enc.Encode([]Text{1})!=nil || b.String()!="[\n  \"<&>\"\n]\n"{return false}
		data,err:=json.MarshalIndent([]int{42},"","")
		if err!=nil||string(data)!="[\n42\n]"{return false}
		var sink broken
		enc=json.NewEncoder(&sink)
		return enc.Encode(1)==io.ErrShortWrite&&enc.Encode(2)==io.ErrShortWrite&&sink.writes==1
	}`)
}

func TestDecodeStream(t *testing.T) {
	run(t, `package main
	import ("encoding/json";"strings";"io")
	type Row struct{N int}
	func Run()bool{
		d:=json.NewDecoder(strings.NewReader("[42] {\"bad\":1}"))
		start,err:=d.Token()
		if err!=nil||start!=json.Delim('[')||!d.More(){return false}
		var n int
		if d.Decode(&n)!=nil||n!=42||d.InputOffset()!=3||d.More(){return false}
		end,err:=d.Token()
		if err!=nil||end!=json.Delim(']'){return false}
		buf,err:=io.ReadAll(d.Buffered())
		if err!=nil||string(buf)!=" {\"bad\":1}"{return false}
		d.DisallowUnknownFields()
		var r Row
		return d.Decode(&r)!=nil&&d.Decode(&r)==io.EOF
	}`)
}

func TestRawMessages(t *testing.T) {
	run(t, `package main
	import "encoding/json"
	type Payload struct { Items []json.RawMessage }
	type Row struct { Input Payload }
	func Run() bool{
		src:=[]byte("{\"Input\":{\"Items\":[null,{\"n\":42}]}}")
		var r Row
		if json.Unmarshal(src,&r)!=nil||len(r.Input.Items)!=2{return false}
		b,e:=json.Marshal(r)
		if e!=nil||string(b)!=string(src){return false}
		src[20]='!'
		if string(r.Input.Items[0])!="null"{return false}
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte("{\"x\":1,\"x\":2}"),&m)!=nil||string(m["x"])!="2"{return false}
		var a=[2]json.RawMessage{nil,[]byte("2")}
		if json.Unmarshal([]byte("[1]"),&a)!=nil||string(a[0])!="1"||a[1]!=nil{return false}
		return json.Unmarshal([]byte("null"),&m)==nil&&m==nil
	}`)
}

func TestDecodeSliceReuse(t *testing.T) {
	run(t, `package main
	import "encoding/json"
	func Run()bool{
		rows:=make([]json.RawMessage,3,5)
		alias:=rows
		if json.Unmarshal([]byte("[42]"),&rows)!=nil || len(rows)!=1 || cap(rows)!=5{return false}
		if &alias[0]!=&rows[0]||string(alias[0])!="42"{return false}
		return json.Unmarshal([]byte("[]"),&rows)==nil && rows!=nil && cap(rows)==0
	}`)
}

func TestNumber(t *testing.T) {
	run(t, `package main
	import "encoding/json"
	type Row struct{ N json.Number }
	func Run()bool{
		var r Row
		if json.Unmarshal([]byte("{\"N\":9007199254740993}"),&r)!=nil{return false}
		n,err:=r.N.Int64()
		if err!=nil||n!=9007199254740993{return false}
		b,err:=json.Marshal(r)
		if err!=nil||string(b)!="{\"N\":9007199254740993}"{return false}
		if _,err=json.Number("9223372036854775808").Int64();err==nil{return false}
		if _,err=json.Marshal(json.Number("01"));err==nil{return false}
		f,err:=json.Number("1.5e1").Float64()
		return err==nil&&f==15
	}`)
}

func TestUseNumber(t *testing.T) {
	run(t, `package main
	import ("encoding/json";"strings")
	func Run()bool{
		d:=json.NewDecoder(strings.NewReader("1 1.00 {\"v\":[9007199254740993]}"))
		var v any
		if d.Decode(&v)!=nil||v!=float64(1){return false}
		d.UseNumber()
		token,err:=d.Token()
		if err!=nil||token!=json.Number("1.00"){return false}
		if d.Decode(&v)!=nil{return false}
		items:=v.(map[string]any)["v"].([]any)
		n,ok:=items[0].(json.Number)
		if !ok||n.String()!="9007199254740993"{return false}
		b,err:=json.Marshal(v)
		return err==nil&&string(b)=="{\"v\":[9007199254740993]}"
	}`)
}

func TestMapInterfaceValues(t *testing.T) {
	run(t, `package main
	import "encoding/json"
	type Row struct { N int }
	type Code int
	func (Code) MarshalJSON() ([]byte,error) {return []byte("42"),nil}
	type Envelope struct { Data map[string]any }
	func Run()bool {
		m:=map[string]any{"x":Row{2},"code":Code(1),"nil":nil}
		b,err:=json.Marshal(m)
		if err!=nil || string(b)!="{\"code\":42,\"nil\":null,\"x\":{\"N\":2}}" {return false}
		if m["x"].(Row).N!=2 || m["code"].(Code)!=1 {return false}
		b,err=json.Marshal(Envelope{map[string]any{"x":&Row{2}}})
		if err!=nil || string(b)!="{\"Data\":{\"x\":{\"N\":2}}}" {return false}
		b,err=json.Marshal(Envelope{})
		if err!=nil || string(b)!="{\"Data\":null}" {return false}
		m["cycle"]=m
		_,err=json.Marshal(m)
		return err!=nil
	}`)
}
