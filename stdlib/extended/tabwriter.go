package extended

import "text/tabwriter"

type tabOutput struct {
	writeFunc
	writer tabwriter.Writer
}

func XgoTabWriter(minwidth, tabwidth, padding int, padchar byte, flags uint) any {
	out := new(tabOutput)
	out.writer.Init(out, minwidth, tabwidth, padding, padchar, flags)
	return out
}

func XgoTabWrite(handle any, write func([]byte) (int, error), p []byte) (int, error) {
	out := handle.(*tabOutput)
	out.writeFunc = write
	defer func() { out.writeFunc = nil }()
	return out.writer.Write(p)
}

func XgoTabFlush(handle any, write func([]byte) (int, error)) error {
	out := handle.(*tabOutput)
	out.writeFunc = write
	defer func() { out.writeFunc = nil }()
	return out.writer.Flush()
}
