package collections

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"maps"
	"math"
	"math/bits"
	"math/cmplx"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type list []int

func Run() string {
	if !resize() {
		return "resize"
	}
	if !compare() {
		return "compare"
	}
	if !ordered() {
		return "ordered"
	}
	if !text() {
		return "text"
	}
	if !numbers() {
		return "numbers"
	}
	return "ok"
}

func resize() bool {
	var empty list
	if slices.Concat(empty, list{}) != nil || slices.Repeat(empty, 0) == nil || slices.Grow(empty, 0) != nil {
		return false
	}
	a := make(list, 5, 8)
	copy(a, list{1, 2, 3, 4, 5})
	// Replacement overlaps both the old interval and the shifted tail.
	b := slices.Replace(a, 1, 2, a[2:]...)
	if &a[0] != &b[0] || !slices.Equal(b, list{1, 3, 4, 5, 3, 4, 5}) {
		return false
	}
	c := slices.Replace(b, 1, 5, b[5:]...)
	if !slices.Equal(c, list{1, 4, 5, 4, 5}) || b[5] != 0 || b[6] != 0 {
		return false
	}
	d := slices.DeleteFunc(c, func(x int) bool { return x == 4 })
	if !slices.Equal(d, list{1, 5, 5}) || c[3] != 0 || c[4] != 0 {
		return false
	}
	a[:8][7] = 42
	g := slices.Grow(d, 8)
	if !slices.Equal(g, d) || cap(g) < 11 || g[:8][7] != 42 || cap(slices.Clip(g)) != len(g) {
		return false
	}
	p := slices.Concat(list{1}, slices.Repeat(list{2, 3}, 2))
	n := 0
	for part := range slices.Chunk(p, 2) {
		if cap(part) != len(part) {
			return false
		}
		n = n*10 + part[0]
	}
	for i, v := range slices.Backward(p) {
		if i != 4 || v != 3 {
			return false
		}
		break
	}
	return n == 133
}

func compare() bool {
	nan := math.NaN()
	if !cmp.Less(nan, 0) || cmp.Compare(nan, nan) != 0 || cmp.Or("", "ok") != "ok" {
		return false
	}
	a, b := list{1, 2}, []string{"a", "bb"}
	eq := func(i int, s string) bool { return i == len(s) }
	if !maps.EqualFunc(map[string]int{"x": 2}, map[string]string{"x": "ab"}, eq) || !slices.EqualFunc(a, b, eq) {
		return false
	}
	if slices.CompareFunc(a, b, func(i int, s string) int { return i - len(s) }) != 0 || slices.Compare(a, a[:1]) != 1 {
		return false
	}
	match := func(x int) bool { return x == 2 }
	return slices.IndexFunc(a, match) == 1 && !slices.ContainsFunc(a[:1], match)
}

type entry struct{ key, id int }

func ordered() bool {
	items := []entry{{2, 1}, {1, 2}, {2, 3}, {1, 4}}
	byKey := func(a, b entry) int { return cmp.Compare(a.key, b.key) }
	if slices.MinFunc(items, byKey).id != 2 || slices.MaxFunc(items, byKey).id != 1 {
		return false
	}
	want := []entry{{1, 2}, {1, 4}, {2, 1}, {2, 3}}
	out := slices.SortedStableFunc(slices.Values(items), byKey)
	if !slices.Equal(out, want) || slices.IsSortedFunc(items, byKey) {
		return false
	}
	slices.SortStableFunc(items, byKey)
	if !slices.Equal(items, want) || !slices.IsSortedFunc(items, byKey) {
		return false
	}
	a := sort.IntSlice{2, 4, 1}
	desc := sort.Reverse(a)
	sort.Sort(desc)
	if !sort.IsSorted(desc) || a[0] != 4 {
		return false
	}
	a.Sort()
	i, found := sort.Find(len(a), func(i int) int { return 2 - a[i] })
	return found && i == a.Search(2) && i == 1
}

func text() bool {
	var zero strings.Replacer
	if zero.Replace("abc") != "abc" {
		return false
	}
	r := strings.NewReplacer("ab", "A", "a", "B", "B", "C")
	var b strings.Builder
	if n, err := r.WriteString(&b, "aba"); err != nil || n != 2 || b.String() != "AB" {
		return false
	}
	if !strings.ContainsFunc("a2", unicode.IsDigit) || !strings.ContainsRune("a界", '界') || strings.ToValidUTF8("x\xff", "?") != "x?" {
		return false
	}
	row := []byte("4=2")
	a, z, ok := bytes.Cut(row, []byte("="))
	if !ok || !bytes.ContainsAny(a, "4") || !bytes.ContainsFunc(z, unicode.IsDigit) || bytes.Runes(z)[0] != '2' {
		return false
	}
	a[0] = '5'
	if row[0] != '5' || string(bytes.Map(func(r rune) rune { return r + 1 }, z)) != "3" {
		return false
	}
	re := regexp.MustCompile("(?P<digit>[0-9])")
	if unicode.To(unicode.UpperCase, 'a') != 'A' || utf8.UTFMax != 4 {
		return false
	}
	return re.SubexpIndex("digit") == 1 && re.FindStringSubmatchIndex("a8")[2] == 1 && string(utf8.AppendRune(nil, unicode.SimpleFold('A'))) == "a"
}

func numbers() bool {
	raw := []byte{42}
	decoded, e := hex.AppendDecode(nil, hex.AppendEncode(nil, raw))
	if e != nil || !bytes.Equal(decoded, raw) {
		return false
	}
	enc := base64.StdEncoding
	decoded, e = enc.AppendDecode(nil, enc.AppendEncode(nil, raw))
	if e != nil || !bytes.Equal(decoded, raw) {
		return false
	}
	if bits.UintSize != strconv.IntSize || math.Sqrt2 != math.Sqrt(2) {
		return false
	}
	sum, carry := bits.Add64(^uint64(0), 1, 0)
	if sum != 0 || carry != 1 || math.FMA(20, 2, 2) != 42 || math.Float64frombits(math.Float64bits(1.5)) != 1.5 {
		return false
	}
	z, e := strconv.ParseComplex("1+2i", 128)
	return e == nil && z == 1+2i && cmplx.Cos(0) == 1 && cmplx.IsNaN(cmplx.NaN())
}
