package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestBufferInterfaces(t *testing.T) {
	p := ixgotest.Compile(t, `import ("bytes"; "io"; "fmt")
func run() bool {
	makeBuffer := bytes.NewBuffer
	data := []byte("abcd")
	b := makeBuffer(data)
	data[0]='A'
	var s fmt.Stringer=b
	var r io.Reader=b
	dst := make([]byte, 3)
	n, err := r.Read(dst)
	if n!=3 || err!=nil || string(dst)!="Abc" || s.String()!="d" { return false }
	var br io.ByteReader=b
	v, err := br.ReadByte()
	if v!='d'||err!=nil{return false}
	if _,err:=br.ReadByte();err!=io.EOF{return false}
	if n,err:=r.Read(nil);n!=0||err!=nil{return false}
	var w io.Writer=b
	if n,err:=w.Write([]byte("ef"));n!=2||err!=nil{return false}
	var sw io.StringWriter=b
	if n,err:=sw.WriteString("g");n!=1||err!=nil{return false}
	if b.WriteByte('h')!=nil || s.String()!="efgh" { return false }
	b.Reset()
	return b.Len()==0 && b.Cap()>=4 && s.String()==""
}`, nil)
	i := ixgotest.New(t, p)
	if _, err := i.Bind("NewBuffer"); err == nil {
		t.Fatal("imported constructor leaked into script package")
	}
	if !ixgotest.Invoke(t, i, "run").Bool() {
		t.Fatal("buffer contents, counts or EOF differ")
	}
}

func TestLibraryReadOnly(t *testing.T) {
	for _, stmt := range []string{"io.EOF = nil", "_ = &io.EOF"} {
		if _, err := compiler.Compile("script.go", "package main; import \"io\"; func f(){"+stmt+"}", nil); err == nil {
			t.Errorf("accepted %s", stmt)
		}
	}
}

func TestByteReader(t *testing.T) {
	p := ixgotest.Compile(t, `import ("bytes";"io")
type partial struct{}
func(partial) Write(p []byte)(int,error){return 1,nil}
func run()bool {
 var zero bytes.Reader
 if n,e:=zero.Read(nil);n!=0||e!=io.EOF{return false}
 raw:=[]byte("a界x")
 r:=bytes.NewReader(raw)
 raw[0]='A'
 if c,e:=r.ReadByte();c!='A'||e!=nil||r.UnreadRune()==nil{return false}
 if c,w,e:=r.ReadRune();c!='界'||w!=3||e!=nil{return false}
 b:=make([]byte,3)
 if n,e:=r.ReadAt(b,4);n!=1||e!=io.EOF||b[0]!='x'||r.UnreadRune()!=nil{return false}
 if off,e:=r.Seek(-1,io.SeekCurrent);off!=0||e!=nil||r.UnreadByte()==nil{return false}
 if _,e:=r.Seek(-1,io.SeekStart);e==nil||r.Len()!=5{return false}
 if _,e:=r.ReadAt(b,-1);e==nil{return false}
 if n,e:=r.WriteTo(partial{});n!=1||e!=io.ErrShortWrite||r.Len()!=4{return false}
 if x,e:=io.ReadAll(r);string(x)!="界x"||e!=nil{return false}
 if off,e:=r.Seek(2,io.SeekEnd);off!=7||e!=nil||r.Len()!=0{return false}
 r.Reset([]byte{0xff,'z'})
 if c,w,e:=r.ReadRune(); c!='�'||w!=1||e!=nil{return false}
 var buf bytes.Buffer
 n,e:=r.WriteTo(&buf)
 return n==1&&e==nil&&buf.String()=="z"&&r.Size()==2&&r.Len()==0
}
`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestByteEquality(t *testing.T) {
	p := ixgotest.Compile(t, `import "bytes"
 func run() bool {
  b:=[]byte("test")
  a:=append([]byte{}, b...)
  if !bytes.Equal(nil,[]byte{}) || !bytes.Equal(a,b) || bytes.Equal(a,b[:2]) {return false}
  a[2]=0
  return !bytes.Equal(a,b) && bytes.Equal(a[:2],b[:2])
 }`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
