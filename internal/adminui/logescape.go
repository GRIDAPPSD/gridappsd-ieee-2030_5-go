package adminui

import (
	"fmt"
	"strconv"
	"strings"
)

// logEsc returns v as text safe to put in a log line: control characters,
// including CR and LF, are written as escapes so a request value cannot start
// a forged line. Use it on every string, error or request-derived value passed
// to log.Printf; numbers stay typed.
func logEsc(v any) string {
	q := strconv.Quote(fmt.Sprint(v))
	s := strings.ReplaceAll(q[1:len(q)-1], "\n", `\n`)
	return strings.ReplaceAll(s, "\r", `\r`)
}
