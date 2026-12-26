package flag

import "os"

// Definitions and their addresses belong to this script instance.
var commandLine = XgoCommandLine(os.Args)
var values = make(map[string]*int)

func Int(name string, value int, usage string) *int {
	XgoFlagInt(commandLine, name, value, usage)
	values[name] = &value
	return &value
}

func Parse() {
	args := os.Args
	if len(args) > 0 {
		args = args[1:]
	}
	code := XgoParseFlags(commandLine, args, os.Stderr.Write, func(name string, value int) {
		*values[name] = value
	})
	if code >= 0 {
		os.Exit(code)
	}
}
