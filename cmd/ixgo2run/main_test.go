package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"strings"
	"testing"
)

func TestRuntimeCLI(t *testing.T) {
	var out bytes.Buffer
	if err := execute([]string{"version"}, nil, &out, io.Discard); err != nil || !strings.HasPrefix(out.String(), "ixgo2run ") {
		t.Fatalf("version: %q, %v", out.String(), err)
	}
	out.Reset()
	if err := execute([]string{"run", "-h"}, nil, io.Discard, &out); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), usage) {
		t.Fatalf("help: %q, %v", out.String(), err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, usage},
		{[]string{"version", "extra"}, "usage: ixgo2run version"},
		{[]string{"run"}, usage},
		{[]string{"main.go"}, usage},
		{[]string{"a.ixb", "b.ixb"}, usage},
		{[]string{"-xgo", "main.xgo"}, "flag provided but not defined"},
		{[]string{"-func=", "a.ixb"}, usage},
		{[]string{"-budget=0", "a.ixb"}, "-budget must be positive"},
	} {
		if err := execute(tc.args, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want %q", tc.args, err, tc.want)
		}
	}
}
