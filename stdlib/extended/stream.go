package extended

// Native parsers retain their stream between calls. Lend the script
// callback only while the caller's activation is live.
type readFunc func([]byte) (int, error)
type writeFunc func([]byte) (int, error)

func (read readFunc) Read(p []byte) (int, error)    { return read(p) }
func (write writeFunc) Write(p []byte) (int, error) { return write(p) }
