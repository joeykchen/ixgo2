package url

import (
	"sort"
	"strings"
)

type URL struct {
	Scheme, Opaque                  string
	User                            *Userinfo
	Host, Path, RawPath             string
	OmitHost, ForceQuery            bool
	RawQuery, Fragment, RawFragment string
}

func (u *URL) XgoNative() any {
	return XgoURL(u.Scheme, u.Opaque, u.User.XgoNative(), u.Host, u.Path, u.RawPath,
		u.OmitHost, u.ForceQuery, u.RawQuery, u.Fragment, u.RawFragment)
}

func Parse(raw string) (*URL, error)           { return parse(raw, false) }
func ParseRequestURI(raw string) (*URL, error) { return parse(raw, true) }

func parse(raw string, request bool) (*URL, error) {
	var u URL
	var user any
	var err error
	u.Scheme, u.Opaque, user, u.Host, u.Path, u.RawPath,
		u.OmitHost, u.ForceQuery, u.RawQuery, u.Fragment, u.RawFragment, err = XgoParseURL(raw, request)
	if err != nil {
		return nil, err
	}
	if user != nil {
		u.User = new(Userinfo)
		u.User.XgoAttach(user)
	}
	return &u, nil
}

type Values map[string][]string

func ParseQuery(raw string) (Values, error) {
	v := make(Values)
	err := XgoParseQuery(raw, func(k string, entries []string) { v[k] = entries })
	return v, err
}

func (u *URL) Query() Values {
	v, _ := ParseQuery(u.RawQuery)
	return v
}

func (v Values) Get(key string) string {
	if entries := v[key]; len(entries) > 0 {
		return entries[0]
	}
	return ""
}

func (v Values) Has(key string) bool   { _, ok := v[key]; return ok }
func (v Values) Del(key string)        { delete(v, key) }
func (v Values) Set(key, value string) { v[key] = []string{value} }
func (v Values) Add(key, value string) { v[key] = append(v[key], value) }

func (v Values) Encode() string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		prefix := QueryEscape(key) + "="
		for _, value := range v[key] {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(prefix)
			b.WriteString(QueryEscape(value))
		}
	}
	return b.String()
}
