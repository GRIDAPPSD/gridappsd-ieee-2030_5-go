package adminui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/GRIDAPPSD/gridappsd-ieee-2030_5-go/internal/sep2embed"
)

// hostileValue carries LF, CR, ESC and U+2028 so an escaper that handles only
// CR and LF still leaves a raw control character in the log.
const hostileValue = "H\nforged: line\r2\x1b[31m\u2028end"

// hostileEscaped is hostileValue as it must appear in a log line, spelled out
// so the expectation does not depend on the escaper under test.
const hostileEscaped = `H\nforged: line\r2\x1b[31m\u2028end`

// captureLog redirects the process-wide logger into a buffer; callers are not
// parallel.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// checkControlLog fails unless out is made only of watts-control lines, holds
// no raw ESC or U+2028, and has exactly one line mentioning want that carries
// every wantEsc fragment.
func checkControlLog(t *testing.T, out, want string, wantEsc ...string) {
	t.Helper()
	if strings.ContainsAny(out, "\x1b\u2028") {
		t.Errorf("raw control character in log output %q", out)
	}
	var hit int
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if !strings.Contains(l, "adminui: watts control") {
			t.Errorf("forged or split log line %q in %q", l, out)
		}
		if !strings.Contains(l, want) {
			continue
		}
		hit++
		for _, e := range wantEsc {
			if !strings.Contains(l, e) {
				t.Errorf("line %q lacks the escaped value %q", l, e)
			}
		}
	}
	if hit != 1 {
		t.Errorf("%d lines mention %q, want 1: %q", hit, want, out)
	}
}

func hostileControlBody(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"mrid": hostileValue, "watts": 500})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Not parallel: it swaps the process-wide log writer.
func TestControlLogLinesEscapeRequestValues(t *testing.T) {
	boom := errors.New("boom " + hostileValue)
	cases := []struct {
		name   string
		remote string
		setup  func(h *ctlHarness)
		want   string
		esc    []string
	}{
		{"accepted", hostileValue, func(*ctlHarness) {}, "watts control accepted", []string{hostileEscaped}},
		{"refused", "127.0.0.1:40000", func(h *ctlHarness) { h.ctl.errFor = map[string]error{hostileValue: boom} },
			"refused", []string{hostileEscaped, "boom " + hostileEscaped}},
		{"follow-on not written", "127.0.0.1:40000", func(h *ctlHarness) {
			h.ctl.err = fmt.Errorf("%w: %w", sep2embed.ErrControlFollowOnNotWritten, boom)
			h.ctl.partial = true
		}, "without its 0 W follow-on", []string{hostileEscaped, "boom " + hostileEscaped}},
		{"cleanup failure", "127.0.0.1:40000", func(h *ctlHarness) { h.ctl.err, h.ctl.partial = boom, true },
			"cleanup failure", []string{hostileEscaped, "boom " + hostileEscaped}},
		{"snapshot failure", "127.0.0.1:40000", func(h *ctlHarness) { h.ctl.snapErr = boom },
			"control snapshot", []string{hostileEscaped, "boom " + hostileEscaped}},
		{"status after issue", "127.0.0.1:40000", func(h *ctlHarness) { h.ctl.respErr = boom },
			" status: ", []string{"boom " + hostileEscaped}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)
			h := newCtlHarness(t, Config{})
			tc.setup(h)
			buf.Reset()

			postControlFrom(t, h.s.Handler(), tc.remote, "application/json", hostileControlBody(t), "localhost")

			checkControlLog(t, buf.String(), tc.want, tc.esc...)
		})
	}
}

// Not parallel: it swaps the process-wide log writer.
func TestControlStatusLogLineEscapesTheError(t *testing.T) {
	buf := captureLog(t)
	h := newCtlHarness(t, Config{})
	sent := h.send(t, `{"mrid":"_bat-1","watts":2000}`)
	h.ctl.snapErr = errors.New("boom " + hostileValue)
	buf.Reset()

	rec := doRequest(t, h.s.Handler(), http.MethodGet, "/apps/soc/api/control/"+sent.ID, "", "localhost")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	checkControlLog(t, buf.String(), " status: ", "boom "+hostileEscaped)
}

// Not parallel: it swaps the process-wide log writer.
func TestControlAllLogLinesEscapeDeviceMRIDs(t *testing.T) {
	cases := []struct {
		name  string
		setup func(h *ctlHarness)
		want  string
		esc   []string
	}{
		// The failing device is the hostile one, so the refusal line carries it.
		{"refused", func(h *ctlHarness) { h.ctl.errFor = map[string]error{hostileValue: errors.New("boom " + hostileValue)} },
			"refused", []string{hostileEscaped, "boom " + hostileEscaped}},
		{"summary ids and remote", func(*ctlHarness) {}, "device=all", []string{hostileEscaped + "=", "from " + hostileEscaped}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)
			h := allHarness(t, hostileValue, "_b")
			tc.setup(h)
			buf.Reset()

			postAllFrom(t, h.s.Handler(), hostileValue, "application/json", `{"watts":10}`, "localhost")

			checkControlLog(t, buf.String(), tc.want, tc.esc...)
		})
	}
}

// Not parallel: it swaps the process-wide log writer.
func TestControlLogLinesKeepNumbersAsDecimalText(t *testing.T) {
	buf := captureLog(t)
	h := allHarness(t, "_a")
	buf.Reset()
	postAllFrom(t, h.s.Handler(), "127.0.0.1:40000", "application/json", `{"watts":10,"durationSeconds":90}`, "localhost")
	if out := buf.String(); !strings.Contains(out, "ok=1 watts=10 duration=90s ids=_a=") {
		t.Errorf("all-devices line = %q, want decimal watts and seconds", out)
	}

	h = newCtlHarness(t, Config{})
	buf.Reset()
	h.send(t, `{"mrid":"_bat-1","watts":-2000,"durationSeconds":120}`)
	if out := buf.String(); !strings.Contains(out, "device=_bat-1 watts=-2000 duration=120s id=") {
		t.Errorf("single line = %q, want decimal watts and seconds", out)
	}
}
