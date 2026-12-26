package tabwriter

import "io"

type Writer struct {
	out    io.Writer
	handle any
}

func NewWriter(output io.Writer, minwidth, tabwidth, padding int, padchar byte, flags uint) *Writer {
	return new(Writer).Init(output, minwidth, tabwidth, padding, padchar, flags)
}

func (w *Writer) Init(output io.Writer, minwidth, tabwidth, padding int, padchar byte, flags uint) *Writer {
	w.out = output
	w.handle = XgoTabWriter(minwidth, tabwidth, padding, padchar, flags)
	return w
}

func (w *Writer) Write(p []byte) (int, error) { return XgoTabWrite(w.handle, w.out.Write, p) }
func (w *Writer) Flush() error                { return XgoTabFlush(w.handle, w.out.Write) }
