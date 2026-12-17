package common

import "net/url"

// URL has mutable fields. Rebuild the native receiver from the current
// fields so methods also observe copies and script-side edits.
func XgoURL(scheme, opaque string, user any, host, path, rawPath string,
	omitHost, forceQuery bool, rawQuery, fragment, rawFragment string) any {
	return &url.URL{
		Scheme: scheme, Opaque: opaque, User: user.(*url.Userinfo),
		Host: host, Path: path, RawPath: rawPath, OmitHost: omitHost,
		ForceQuery: forceQuery, RawQuery: rawQuery, Fragment: fragment, RawFragment: rawFragment,
	}
}

func XgoParseURL(raw string, request bool) (
	scheme, opaque string, user any, host, path, rawPath string,
	omitHost, forceQuery bool, rawQuery, fragment, rawFragment string, err error,
) {
	parse := url.Parse
	if request {
		parse = url.ParseRequestURI
	}
	u, err := parse(raw)
	if err != nil {
		return
	}
	if u.User != nil {
		user = u.User
	}
	return u.Scheme, u.Opaque, user, u.Host, u.Path, u.RawPath,
		u.OmitHost, u.ForceQuery, u.RawQuery, u.Fragment, u.RawFragment, nil
}

func XgoParseQuery(raw string, add func(string, []string)) error {
	values, err := url.ParseQuery(raw)
	for key, entries := range values {
		add(key, entries)
	}
	return err
}
