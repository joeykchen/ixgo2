package extended

import (
	"bufio"
	"bytes"
	"container/heap"
	"container/list"
	"container/ring"
	"encoding/csv"
	"encoding/xml"
	"io"
	"math/big"
	"math/rand"
	"net/http"
	"strings"
	"text/tabwriter"
	"text/template"
)

type source struct{ n int64 }

func (s *source) Seed(v int64) { s.n = v }
func (s *source) Int63() int64 { s.n++; return s.n }

func Run() string {
	if !xmlData() {
		return "xml"
	}
	x := big.NewInt(6)
	y, ok := x.SetString("6", 10)
	if !ok || x != y || x.Mul(x, big.NewInt(7)) != x || x.Uint64() != 42 {
		return "big"
	}
	var f big.Float
	rat := big.NewRat(6, 4)
	vf, acc := f.SetPrec(80).SetRat(rat).Float64()
	if f.Prec() != 80 || f.Sign() != 1 || vf != 1.5 || acc != big.Exact || rat.RatString() != "3/2" {
		return "big float"
	}
	var zero big.Rat
	if f.SetRat(&zero) != &f || f.Sign() != 0 || zero.String() != "0/1" {
		return "big zero"
	}
	s := new(source)
	r := rand.New(s)
	r.Seed(7)
	if r.Int63() != 8 || s.n != 8 {
		return "source"
	}
	r = rand.New(rand.NewSource(7))
	v := r.Intn(10)
	r.Seed(7)
	if r.Intn(10) != v {
		return "seed"
	}
	if !containers() {
		return "containers"
	}
	l := list.New()
	p := l.PushBack(7)
	q := l.InsertBefore("value", p)
	if l.Front() != q || q.Next() != p || p.Prev() != q {
		return "list"
	}
	l.MoveToBack(q)
	if l.Back() != q || l.Remove(p).(int) != 7 || l.Len() != 1 || q.Prev() != nil {
		return "list remove"
	}
	if !scanner() {
		return "scanner"
	}
	if !tabWriter() {
		return "tab writer"
	}
	if !csvWriter() {
		return "csv writer"
	}
	reader := csv.NewReader(strings.NewReader("a;b\n1;2\n"))
	reader.Comma = ';'
	line, err := reader.Read()
	if err != nil || line[1] != "b" || reader.FieldsPerRecord != 2 {
		return "csv"
	}
	line, err = reader.Read()
	if err != nil || line[0] != "1" {
		return "csv next"
	}
	if _, err = reader.Read(); err != io.EOF {
		return "csv end"
	}
	t, err := template.New("demo").Parse("Hello {{.}}")
	if err != nil || t.Lookup("demo") != t {
		return "template"
	}
	var out bytes.Buffer
	if err = t.Execute(&out, 42); err != nil || out.String() != "Hello 42" {
		return "template execute"
	}
	if err = t.ExecuteTemplate(failedWriter{}, t.Name(), 42); err == nil {
		return "template write error"
	}
	return t.Name() + " " + http.StatusText(http.StatusOK) + " " + x.String()
}

func scanner() bool {
	s := bufio.NewScanner(strings.NewReader("one\r\ntwo"))
	if !s.Scan() || s.Text() != "one" || !s.Scan() || string(s.Bytes()) != "two" || s.Scan() || s.Err() != nil {
		return false
	}
	s = bufio.NewScanner(strings.NewReader("a  b"))
	s.Buffer(make([]byte, 1), bufio.MaxScanTokenSize)
	s.Split(bufio.ScanWords)
	return s.Scan() && s.Text() == "a" && s.Scan() && s.Text() == "b" && !s.Scan() && s.Err() == nil
}

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) { return 0, io.ErrShortWrite }

func tabWriter() bool {
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 0, 1, ' ', tabwriter.AlignRight)
	data := []byte("abc\t1\nx\t2\n")
	n, err := w.Write(data)
	if err != nil || n != len(data) || w.Flush() != nil || buf.String() != " abc1\n   x2\n" {
		return false
	}
	w.Init(failedWriter{}, 0, 0, 1, ' ', 0)
	_, err = w.Write([]byte("bad\n"))
	return err == io.ErrShortWrite
}

func csvWriter() bool {
	var out bytes.Buffer
	w := csv.NewWriter(&out)
	w.Comma = ';'
	w.UseCRLF = true
	if w.Write([]string{"abc", "a;b"}) != nil || out.Len() != 0 {
		return false
	}
	w.Flush()
	if w.Error() != nil || out.String() != "abc;\"a;b\"\r\n" {
		return false
	}
	return csv.NewWriter(failedWriter{}).WriteAll([][]string{{"bad"}}) == io.ErrShortWrite
}

type invoice struct {
	ID    int `xml:"id,attr"`
	Total int
}

func xmlData() bool {
	var v invoice
	if err := xml.Unmarshal([]byte(`<invoice id="7"><Total>42</Total></invoice>`), &v); err != nil || v.ID != 7 || v.Total != 42 {
		return false
	}
	if xml.Unmarshal([]byte("<invoice>"), &v) == nil {
		return false
	}
	b, err := xml.MarshalIndent(&v, "", "  ")
	if err != nil || string(b) != "<invoice id=\"7\">\n  <Total>42</Total>\n</invoice>" {
		return false
	}
	type message struct {
		XMLName xml.Name
		Value   int
	}
	var m message
	if xml.Unmarshal([]byte(`<row xmlns="urn:example"><Value>1</Value></row>`), &m) != nil || m.XMLName.Local != "row" || m.XMLName.Space != "urn:example" {
		return false
	}
	type ID int
	b, err = xml.Marshal([]any{nil, m, []ID{1, 2}, "a&b"})
	return err == nil && string(b) == `<row xmlns="urn:example"><Value>1</Value></row><ID>1</ID><ID>2</ID><string>a&amp;b</string>`
}

type numbers []int

func (h numbers) Len() int           { return len(h) }
func (h numbers) Less(i, j int) bool { return h[i] < h[j] }
func (h numbers) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *numbers) Push(v any)        { *h = append(*h, v.(int)) }
func (h *numbers) Pop() any {
	i := h.Len() - 1
	x := (*h)[i]
	*h = (*h)[:i]
	return x
}

func containers() bool {
	h := numbers{4, 3, 1}
	heap.Init(&h)
	heap.Push(&h, 2)
	if heap.Remove(&h, 1) != 2 || heap.Pop(&h) != 1 {
		return false
	}
	h[1] = 0
	heap.Fix(&h, 1)
	if heap.Pop(&h) != 0 || heap.Pop(&h) != 3 {
		return false
	}

	var r ring.Ring
	if r.Next() != &r || ring.New(0).Len() != 0 {
		return false
	}
	r.Value = 1
	s := ring.New(2)
	s.Value, s.Next().Value = 2, 3
	if r.Link(s) != &r || r.Move(-1) != s.Next() || r.Prev().Next() != &r {
		return false
	}
	n := 0
	r.Do(func(v any) { n = 10*n + v.(int) })
	return n == 123 && r.Unlink(2) == s && r.Len() == 1 && s.Len() == 2
}
