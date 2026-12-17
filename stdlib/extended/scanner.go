package extended

import "bufio"

type scanner struct {
	readFunc
	split bufio.SplitFunc
	scan  *bufio.Scanner
}

func XgoScanner() any {
	s := new(scanner)
	s.scan = bufio.NewScanner(s)
	return s
}

func XgoScanBuffer(handle any, buf []byte, max int) { handle.(*scanner).scan.Buffer(buf, max) }

func XgoScanSplit(handle any) {
	s := handle.(*scanner)
	s.scan.Split(func(data []byte, eof bool) (int, []byte, error) { return s.split(data, eof) })
}

func XgoScan(handle any, read func([]byte) (int, error), split func([]byte, bool) (int, []byte, error)) (bool, []byte, error) {
	s := handle.(*scanner)
	s.readFunc, s.split = read, split
	defer func() { s.readFunc, s.split = nil, nil }()
	ok := s.scan.Scan()
	return ok, s.scan.Bytes(), s.scan.Err()
}
