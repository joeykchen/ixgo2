package extended

import (
	"flag"
	"io"
)

// Never consult the host command line or let a parse error exit the host.
func XgoCommandLine(args []string) any {
	var name string
	if len(args) > 0 {
		name = args[0]
	}
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

func XgoFlagInt(handle any, name string, value int, usage string) {
	handle.(*flag.FlagSet).Int(name, value, usage)
}

func XgoParseFlags(handle any, args []string, write func([]byte) (int, error), set func(string, int)) int {
	f := handle.(*flag.FlagSet)
	f.SetOutput(writeFunc(write))
	defer f.SetOutput(io.Discard)
	switch f.Parse(args) {
	case nil:
		f.Visit(func(v *flag.Flag) { set(v.Name, v.Value.(flag.Getter).Get().(int)) })
		return -1
	case flag.ErrHelp:
		return 0
	default:
		return 2
	}
}
