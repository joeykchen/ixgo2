package main

import (
	"bufio"
	"bytes"
	"fmt"
	"go/scanner"
	"go/token"
	"io"
	"os"
	"strings"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type session struct {
	*compiler.Repl
	bindings ixgo2.Bindings
	out      io.Writer
	xgo      bool
}

func (r *session) run(in io.Reader, diag io.Writer, budget int, expression *string) error {
	r.bindings = ixgo2.PrintBindings(r.out)
	reset := func() {
		r.Repl = compiler.NewRepl(r.bindings)
		r.Budget = budget
		r.Options.ExposeMethods = true
	}
	reset()
	if expression != nil {
		return r.evaluate(*expression)
	}
	interactive := false
	if f, ok := in.(*os.File); ok {
		info, err := f.Stat()
		interactive = err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	reader := bufio.NewReader(in)
	var source bytes.Buffer
	for {
		if interactive {
			prompt := "> "
			if source.Len() > 0 {
				prompt = "... "
			}
			if _, err := fmt.Fprint(diag, prompt); err != nil {
				return err
			}
		}
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		source.WriteString(line)
		if err == nil && incomplete(source.Bytes()) {
			continue
		}
		input := strings.TrimSpace(source.String())
		source.Reset()
		switch input {
		case "":
		case ":quit", ":q":
			return nil
		case ":xgo", ":go":
			r.xgo = input == ":xgo"
		case ":reset":
			reset()
		case ":help":
			fmt.Fprintln(r.out, ":go   :xgo   :inspect name   :source   :reset   :quit")
		case ":source":
			fmt.Fprint(r.out, r.Source())
		default:
			if evalErr := r.evaluate(input); evalErr != nil {
				fmt.Fprintln(diag, evalErr)
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}

func (r *session) evaluate(src string) error {
	if name, ok := strings.CutPrefix(src, ":inspect "); ok {
		sym, ok := r.Program().GetSymbol(strings.TrimSpace(name))
		if !ok {
			return fmt.Errorf("unknown symbol %s", name)
		}
		_, err := fmt.Fprintf(r.out, "%s %s.%s\n", sym.Kind, sym.PackagePath, sym.Name)
		return err
	}
	_, values, err := r.eval(src)
	if err != nil || len(values) == 0 {
		return err
	}
	// Eval interleaves each result with its Go type name.
	results := values[:0]
	for i := 0; i < len(values); i += 2 {
		results = append(results, values[i])
	}
	_, err = fmt.Fprintln(r.out, results...)
	return err
}

func inputScanner(src []byte, mode scanner.Mode) scanner.Scanner {
	var s scanner.Scanner
	s.Init(token.NewFileSet().AddFile("", -1, len(src)), src, func(token.Position, string) {}, mode)
	return s
}

// Use Go tokens so delimiters inside comments and strings do not control the prompt.
func incomplete(src []byte) bool {
	s := inputScanner(src, scanner.ScanComments)
	depth := 0
	for {
		_, tok, lit := s.Scan()
		switch tok {
		case token.LPAREN, token.LBRACE, token.LBRACK:
			depth++
		case token.RPAREN, token.RBRACE, token.RBRACK:
			depth--
		case token.STRING:
			if strings.HasPrefix(lit, "`") && (len(lit) == 1 || !strings.HasSuffix(lit, "`")) {
				return true
			}
		case token.COMMENT:
			if strings.HasPrefix(lit, "/*") && !strings.HasSuffix(lit, "*/") {
				return true
			}
		case token.EOF:
			return depth > 0
		}
	}
}
