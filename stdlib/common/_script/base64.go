package base64

const (
	NoPadding  = -1
	StdPadding = '='
	alphabet   = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

var (
	StdEncoding    = NewEncoding(alphabet + "+/")
	URLEncoding    = NewEncoding(alphabet + "-_")
	RawStdEncoding = StdEncoding.WithPadding(NoPadding)
	RawURLEncoding = URLEncoding.WithPadding(NoPadding)
)
