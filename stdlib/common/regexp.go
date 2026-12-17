package common

import "regexp"

// XgoRegexpMatches forwards rows separately because the static binding ABI
// supports []string but not [][]string.
func XgoRegexpMatches(handle any, s string, n int, yield func([]string)) {
	for _, row := range handle.(*regexp.Regexp).FindAllStringSubmatch(s, n) {
		yield(row)
	}
}
