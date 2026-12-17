package bufio

import "io"

type SplitFunc func([]byte, bool) (int, []byte, error)

type Scanner struct {
	in     io.Reader
	handle any
	split  SplitFunc
	token  []byte
	err    error
}

func NewScanner(in io.Reader) *Scanner        { return &Scanner{in: in, handle: XgoScanner()} }
func (s *Scanner) Buffer(buf []byte, max int) { XgoScanBuffer(s.handle, buf, max) }
func (s *Scanner) Split(split SplitFunc) {
	XgoScanSplit(s.handle)
	s.split = split
}
func (s *Scanner) Scan() bool {
	var ok bool
	ok, s.token, s.err = XgoScan(s.handle, s.in.Read, s.split)
	return ok
}
func (s *Scanner) Bytes() []byte { return s.token }
func (s *Scanner) Text() string  { return string(s.token) }
func (s *Scanner) Err() error    { return s.err }
