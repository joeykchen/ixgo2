package extended

import "encoding/csv"

type csvInput struct {
	readFunc
	parser *csv.Reader
}

// XgoCSVInput creates the underlying CSV parser for a script reader.
func XgoCSVInput() any {
	in := new(csvInput)
	in.parser = csv.NewReader(in)
	return in
}

// XgoReadCSV reads one record and returns any inferred field count.
func XgoReadCSV(handle any, next func([]byte) (int, error), comma, comment rune, count int, lazy, trim, reuse bool) ([]string, int, error) {
	in := handle.(*csvInput)
	r := in.parser
	r.Comma, r.Comment, r.FieldsPerRecord = comma, comment, count
	r.LazyQuotes, r.TrimLeadingSpace, r.ReuseRecord = lazy, trim, reuse
	in.readFunc = next
	defer func() { in.readFunc = nil }()
	v, err := r.Read()
	return v, r.FieldsPerRecord, err
}

type csvOutput struct {
	writeFunc
	writer *csv.Writer
}

func XgoCSVOutput() any {
	out := new(csvOutput)
	out.writer = csv.NewWriter(out)
	return out
}

func XgoWriteCSV(handle any, write func([]byte) (int, error), row []string, comma rune, crlf bool) error {
	out := handle.(*csvOutput)
	out.writeFunc = write
	defer func() { out.writeFunc = nil }()
	out.writer.Comma, out.writer.UseCRLF = comma, crlf
	return out.writer.Write(row)
}

func XgoFlushCSV(handle any, write func([]byte) (int, error)) {
	out := handle.(*csvOutput)
	out.writeFunc = write
	defer func() { out.writeFunc = nil }()
	out.writer.Flush()
}

func XgoCSVError(handle any) error { return handle.(*csvOutput).writer.Error() }
