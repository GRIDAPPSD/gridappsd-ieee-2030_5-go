package adminui

import (
	"fmt"
	"strconv"
	"strings"
)

// logEsc returns v as text safe to put in a log line: control characters,
// including CR and LF, are written as escapes so a request value cannot start
// a forged line. Numbers stay typed and need no escaping.
func logEsc(v any) string {
	q := strconv.Quote(fmt.Sprint(v))
	// No-ops after Quote; kept so code scanning recognizes the sanitizer.
	s := strings.ReplaceAll(q[1:len(q)-1], "\n", `\n`)
	return strings.ReplaceAll(s, "\r", `\r`)
}
