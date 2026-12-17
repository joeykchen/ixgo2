package common

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"maps"
	"math"
	"math/bits"
	"math/cmplx"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Scores []int

func collections() bool {
	s := Scores{4, 2, 1, 4, 3}
	out := slices.Clone(s)
	slices.Sort(out)
	if !slices.IsSorted(out) || !slices.Equal(out, Scores{1, 2, 3, 4, 4}) || !slices.Contains(out, 2) || s[0] != 4 {
		return false
	}
	slices.SortFunc(out, func(a, b int) int { return b - a })
	if out[0] != 4 || out[4] != 1 {
		return false
	}
	f := []float64{4, math.NaN(), 2}
	slices.Sort(f)
	if !math.IsNaN(f[0]) || f[1] != 2 {
		return false
	}
	var nilMap map[string]int
	if maps.Clone(nilMap) != nil {
		return false
	}
	m := map[string]int{"x": 1, "y": 2}
	c := maps.Clone(m)
	maps.DeleteFunc(c, func(k string, v int) bool { return v == 1 })
	if len(c) != 1 || len(m) != 2 {
		return false
	}
	maps.Copy(c, m)
	if !maps.Equal(m, c) {
		return false
	}
	a := []int{8, 7, 6}
	sort.Ints(a)
	sort.Slice(a, func(i, j int) bool { return a[i] > a[j] })
	return a[0] == 8 && sort.Search(10, func(i int) bool { return i >= 6 }) == 6
}

func Run() string {
	if !urls() {
		return "url"
	}
	if !tools() {
		return "tools"
	}
	if !sortObjects() {
		return "sort objects"
	}
	if !iterators() {
		return "iterators"
	}
	if !collections() {
		return "collections"
	}
	var order binary.ByteOrder = binary.BigEndian
	b := make([]byte, 8)
	order.PutUint16(b, 258)
	if order.Uint16(b) != 258 || binary.LittleEndian.Uint16(b) != 513 {
		return "binary"
	}
	r, err := regexp.Compile("[")
	if err == nil || r != nil {
		return "regexp error"
	}
	r, err = regexp.Compile("[a-z]+")
	if err != nil || !r.MatchString("abc") || r.ReplaceAllStringFunc("a1b", func(s string) string { return s + s }) != "aa1bb" {
		return "regexp"
	}
	v, err := strconv.Atoi("42")
	if err != nil || !unicode.IsLetter('你') || utf8.RuneCountInString("你好") != 2 {
		return "decode"
	}
	s := url.QueryEscape(path.Join("p", "a b", strconv.Itoa(v)))
	encoded := base64.RawURLEncoding.EncodeToString([]byte(s))
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "base64"
	}
	return string(decoded)
}

func iterators() bool {
	s := Scores{1, 1, 2, 2, 2, 4}
	uniq := slices.Compact(s)
	if !slices.Equal(uniq, Scores{1, 2, 4}) || !slices.Equal(s[3:], Scores{0, 0, 0}) {
		return false
	}
	dup := slices.Insert(uniq, 1, uniq[1:]...)
	if !slices.Equal(dup, Scores{1, 2, 4, 2, 4}) {
		return false
	}
	back := slices.Delete(dup, 1, 3)
	if len(back) != 3 || dup[3] != 0 || dup[4] != 0 || slices.Min(back) != 1 || slices.Max(back) != 4 {
		return false
	}
	scores := Scores{2, 1, 2, 4}
	m := maps.Collect(slices.All(scores))
	k := slices.Sorted(maps.Keys(m))
	v := slices.Collect(maps.Values(m))
	slices.Sort(v)
	if !slices.Equal(k, []int{0, 1, 2, 3}) || !slices.Equal(v, []int{1, 2, 2, 4}) {
		return false
	}
	if i, ok := slices.BinarySearch(v, 2); !ok || i != 1 {
		return false
	}
	if i, ok := slices.BinarySearch(v, 3); ok || i != 3 {
		return false
	}
	if i, ok := slices.BinarySearch([]float64{math.NaN(), 1}, math.NaN()); !ok || i != 0 {
		return false
	}
	if !math.IsNaN(slices.Max([]float64{1, math.NaN()})) {
		return false
	}
	if slices.Collect(slices.Values([]int{})) != nil {
		return false
	}
	seen := 0
	for range maps.All(m) {
		seen++
		break
	}
	return seen == 1
}

func tools() bool {
	s := strings.Map(func(r rune) rune { return r + 1 }, "abc")
	if strings.Index(s, "cd") != 1 || strings.ReplaceAll(s, "b", "B") != "Bcd" || !slices.Equal(strings.Fields("a  b"), strings.SplitN("a,b", ",", 2)) {
		return false
	}
	data := strconv.AppendInt([]byte("hi"), 42, 10)
	if bytes.Index(data, []byte("42")) != 2 || hex.EncodeToString(data) != "68693432" || crc32.ChecksumIEEE([]byte("123456789")) != 0xcbf43926 {
		return false
	}
	if filepath.Ext("a.b.c") != ".c" || bits.OnesCount64(1<<63|3) != 3 || cmplx.Abs(3+4i) != 5 {
		return false
	}
	re := regexp.MustCompile("([a-z])([0-9]+)")
	rows := re.FindAllStringSubmatch("b42 a9", -1)
	return re.FindAllStringSubmatch("x", -1) == nil && len(rows) == 2 && rows[0][2] == "42" && rows[1][1] == "a"
}

type entry struct {
	N  int
	ID string
}

func sortObjects() bool {
	s := []entry{{3, "a"}, {2, "b"}, {1, "c"}, {2, "d"}}
	first := &s[0]
	less := func(i, j int) bool { return s[i].N < s[j].N }
	if sort.SliceIsSorted(s, less) {
		return false
	}
	sort.SliceStable(s, less)
	if !sort.SliceIsSorted(s, less) || first != &s[0] || first.ID != "c" || s[1].ID != "b" || s[2].ID != "d" || s[3].ID != "a" {
		return false
	}
	p := []*entry{&s[2], &s[0], &s[3]}
	sort.Slice(p, func(i, j int) bool { return p[i].N < p[j].N })
	return p[0] == first && p[1] == &s[2] && p[2] == &s[3]
}

func urls() bool {
	u, err := url.Parse("https://user:key@example.org:99/a%2Fb?a=1&a=2#top")
	if err != nil || u.Path != "/a/b" || u.EscapedPath() != "/a%2Fb" || u.Hostname() != "example.org" || u.Port() != "99" || u.User.Username() != "user" {
		return false
	}
	if p, ok := u.User.Password(); !ok || p != "key" {
		return false
	}
	q := u.Query()
	if !q.Has("a") || q.Get("a") != "1" || len(q["a"]) != 2 {
		return false
	}
	q.Add("a", "3")
	q.Set("z", "hi there")
	u.RawQuery = q.Encode()
	u.User = nil
	u.Path = "/new path"
	if u.String() != "https://example.org:99/new%20path?a=1&a=2&a=3&z=hi+there#top" {
		return false
	}
	if _, err = url.Parse("%xx"); err == nil {
		return false
	}
	u.User = url.UserPassword("next", "secret")
	if !strings.HasPrefix(u.Redacted(), "https://next:xxxxx@") {
		return false
	}
	v, err := url.ParseRequestURI("/abc?")
	return err == nil && v.User == nil && v.RequestURI() == "/abc?"
}
