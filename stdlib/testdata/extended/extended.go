package extended

import (
	"bufio"
	"bytes"
	"container/list"
	"encoding/csv"
	"encoding/xml"
	"io"
	"math/big"
	"math/rand"
	"net/http"
	"strings"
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
