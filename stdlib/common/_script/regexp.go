package regexp

func (r *Regexp) FindAllStringSubmatch(s string, n int) [][]string {
	var rows [][]string
	XgoRegexpMatches(r.XgoNative(), s, n, func(row []string) {
		rows = append(rows, row)
	})
	return rows
}
