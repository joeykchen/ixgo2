// Package log routes fatal messages and exits through the script bindings.
package log

import (
	"fmt"
	"os"
)

func Fatal(v ...any)                 { fatal(fmt.Sprint(v...)) }
func Fatalf(format string, v ...any) { fatal(fmt.Sprintf(format, v...)) }
func Fatalln(v ...any)               { fatal(fmt.Sprintln(v...)) }

func fatal(s string) {
	if len(s) == 0 || s[len(s)-1] != '\n' {
		s += "\n"
	}
	fmt.Print(s)
	os.Exit(1)
}
