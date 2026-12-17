package spxscript

import (
	"fmt"
	"go/scanner"
	"go/token"
	"strconv"
	"strings"
)

// Event maps an SPX event and optional static selector to a generated handler.
type Event struct {
	Name, Key, Func string
}

type part struct {
	kind   token.Token
	lo, hi int
	text   string
	mate   int // matching closing delimiter for an opener
}

// Lower preserves line numbers, including inside comments and raw strings.
// Event syntax is onName [identifier-or-string,] => { statements }.
func Lower(filename, source string) (string, []Event, error) {
	source = strings.TrimPrefix(source, "\uFEFF")
	file := token.NewFileSet().AddFile(filename, -1, len(source))
	parts, err := scan(file, source)
	if err != nil {
		return "", nil, err
	}
	used := make(map[string]bool)
	for _, p := range parts {
		if p.kind == token.IDENT && strings.HasPrefix(p.text, "IXEvent") {
			used[p.text] = true
		}
	}

	var events []Event
	depth, seq := 0, 0
	for i := 0; i < len(parts); {
		p := parts[i]
		switch p.kind {
		case token.SEMICOLON:
			i++
		case token.LBRACE:
			depth++
			i++
		case token.RBRACE:
			depth--
			i++
		case token.IF, token.ELSE, token.FOR, token.SWITCH, token.SELECT, token.FUNC:
			// Semicolons in a control header do not begin a command.
			i = until(parts, i+1, token.LBRACE)
		case token.CASE, token.DEFAULT:
			i = until(parts, i+1, token.COLON) + 1
		default:
			if depth == 0 && p.kind == token.IDENT {
				event, brace, err := header(parts, i)
				if err != nil {
					return "", nil, fmt.Errorf("%s: %w", file.Position(file.Pos(p.lo)), err)
				}
				for {
					event.Func = "IXEvent" + strconv.Itoa(seq)
					seq++
					if !used[event.Func] {
						break
					}
				}
				events = append(events, event)
				// Keeping the parameter list open suppresses semicolon
				// insertion for a multi-line header or selector.
				parts[i].text = "func " + event.Func + "("
				parts[brace].text = ") {"
				for j := i + 1; j < brace; j++ {
					parts[j].text = strings.Repeat("\n", strings.Count(parts[j].text, "\n"))
				}
				i = brace
				continue
			}
			end := until(parts, i, token.SEMICOLON)
			if depth > 0 && p.kind == token.IDENT {
				if err := command(parts[i:end]); err != nil {
					return "", nil, fmt.Errorf("%s: %w", file.Position(file.Pos(p.lo)), err)
				}
			}
			i = end
		}
	}

	var out strings.Builder
	out.Grow(len(source) + 16)
	out.WriteString("package main; ")
	cursor := 0
	for _, p := range parts {
		out.WriteString(source[cursor:p.lo]) // preserve spaces and comments
		out.WriteString(p.text)
		cursor = p.hi
	}
	out.WriteString(source[cursor:])
	return out.String(), events, nil
}

func header(parts []part, i int) (Event, int, error) {
	e := Event{Name: parts[i].text}
	i++
	if !strings.HasPrefix(e.Name, "on") || len(e.Name) <= 2 {
		return e, 0, fmt.Errorf("expected an event declaration, got %q", e.Name)
	}
	if i+1 < len(parts) && parts[i+1].kind == token.COMMA {
		switch parts[i].kind {
		case token.STRING:
			var err error
			e.Key, err = strconv.Unquote(parts[i].text)
			if err != nil {
				return e, 0, err
			}
		case token.IDENT:
			e.Key = parts[i].text
		default:
			return e, 0, fmt.Errorf("%s requires a string or identifier selector", e.Name)
		}
		i += 2
	}
	if i+2 >= len(parts) || parts[i].kind != token.ASSIGN || parts[i+1].kind != token.GTR ||
		parts[i].hi != parts[i+1].lo || parts[i+2].kind != token.LBRACE {
		return e, 0, fmt.Errorf("expected %s [string or identifier,] => { ... }", e.Name)
	}
	return e, i + 2, nil
}

// Skip balanced groups so an argument list, composite literal or closure
// cannot terminate the enclosing statement.
func until(parts []part, i int, stop token.Token) int {
	for i < len(parts) && parts[i].kind != stop && parts[i].kind != token.RBRACE {
		if parts[i].mate > i {
			i = parts[i].mate
		}
		i++
	}
	return i
}

func command(stmt []part) error {
	last := 0
	for last+2 < len(stmt) && stmt[last+1].kind == token.PERIOD && stmt[last+2].kind == token.IDENT {
		last += 2
	}
	if last+1 == len(stmt) {
		stmt[last].text += "()"
		return nil
	}
	next := stmt[last+1]
	if next.lo == stmt[last].hi {
		return nil
	}
	// Leave assignments, increments and ordinary parenthesized calls alone.
	switch next.kind {
	case token.IDENT, token.INT, token.FLOAT, token.CHAR, token.STRING,
		token.SUB, token.ADD, token.NOT, token.XOR, token.AND, token.MUL:
		for _, arg := range stmt[last+1:] {
			if arg.kind == token.ASSIGN {
				return fmt.Errorf("%s: named arguments are unsupported", stmt[last].text)
			}
		}
		stmt[last].text += "("
		stmt[len(stmt)-1].text += ")"
	}
	return nil
}

func scan(file *token.File, source string) ([]part, error) {
	var s scanner.Scanner
	var first error
	s.Init(file, []byte(source), func(pos token.Position, msg string) {
		if first == nil {
			first = fmt.Errorf("%s: %s", pos, msg)
		}
	}, 0)
	var parts []part
	var stack []int
	for {
		pos, kind, literal := s.Scan()
		if first != nil {
			return nil, first
		}
		if kind == token.EOF {
			break
		}
		lo := file.Offset(pos)
		if literal == "" {
			literal = kind.String()
		}
		hi := lo + len(literal)
		if kind == token.SEMICOLON && literal == "\n" {
			hi = lo // implicit semicolon, possibly inside a block comment
		}
		if kind == token.STRING && source[lo] == '`' {
			// go/scanner strips carriage returns in raw strings.
			hi = lo + 2 + strings.IndexByte(source[lo+1:], '`')
		}
		if kind == token.IDENT && literal == "s" && len(parts) > 0 {
			prev := &parts[len(parts)-1]
			if prev.hi == lo && (prev.kind == token.FLOAT || prev.kind == token.INT) {
				prev.hi = hi // time literals such as wait 0.1s use seconds
				continue
			}
		}
		switch kind {
		case token.LBRACE, token.LPAREN, token.LBRACK:
			stack = append(stack, len(parts))
		case token.RBRACE, token.RPAREN, token.RBRACK:
			if len(stack) == 0 || parts[stack[len(stack)-1]].kind != opening[kind] {
				return nil, fmt.Errorf("%s: unmatched %s", file.Position(pos), kind)
			}
			parts[stack[len(stack)-1]].mate = len(parts)
			stack = stack[:len(stack)-1]
		}
		parts = append(parts, part{kind: kind, lo: lo, hi: hi, text: source[lo:hi]})
	}
	if len(stack) > 0 {
		p := parts[stack[len(stack)-1]]
		return nil, fmt.Errorf("%s: unclosed %s", file.Position(file.Pos(p.lo)), p.kind)
	}
	return parts, nil
}

var opening = [...]token.Token{
	token.RPAREN: token.LPAREN,
	token.RBRACK: token.LBRACK,
	token.RBRACE: token.LBRACE,
}
