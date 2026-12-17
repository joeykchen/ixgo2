package csv

import "io"

type Reader struct {
	Comma, Comment                            rune
	FieldsPerRecord                           int
	LazyQuotes, TrimLeadingSpace, ReuseRecord bool
	in                                        io.Reader
	handle                                    any
}

func NewReader(in io.Reader) *Reader { return &Reader{Comma: ',', in: in, handle: XgoCSVInput()} }
func (r *Reader) Read() ([]string, error) {
	line, n, err := XgoReadCSV(r.handle, r.in.Read, r.Comma, r.Comment, r.FieldsPerRecord, r.LazyQuotes, r.TrimLeadingSpace, r.ReuseRecord)
	r.FieldsPerRecord = n
	return line, err
}

func (r *Reader) ReadAll() ([][]string, error) {
	var records [][]string
	for {
		row, err := r.Read()
		if err == io.EOF {
			return records, nil
		}
		if err != nil {
			return nil, err
		}
		if r.ReuseRecord {
			row = append([]string(nil), row...)
		}
		records = append(records, row)
	}
}

type Writer struct {
	Comma   rune
	UseCRLF bool
	out     io.Writer
	handle  any
}

func NewWriter(out io.Writer) *Writer { return &Writer{Comma: ',', out: out, handle: XgoCSVOutput()} }
func (w *Writer) Write(row []string) error {
	return XgoWriteCSV(w.handle, w.out.Write, row, w.Comma, w.UseCRLF)
}
func (w *Writer) Flush()       { XgoFlushCSV(w.handle, w.out.Write) }
func (w *Writer) Error() error { return XgoCSVError(w.handle) }

func (w *Writer) WriteAll(rows [][]string) error {
	for _, row := range rows {
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}
