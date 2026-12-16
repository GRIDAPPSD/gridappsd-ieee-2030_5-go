package adminui

import (
	"bytes"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
)

// Not parallel: it swaps the process-wide log writer.
func TestControlLogLinesEscapeRequestValues(t *testing.T) {
	const hostile = "_pv\nforged: line\r2"
	const body = `{"mrid":"_pv\nforged: line\r2","watts":500}`
	const escaped = `_pv\nforged: line\r2`

	cases := []struct {
		name  string
		setup func(h *ctlHarness)
		want  string
	}{
		{"accepted", func(*ctlHarness) {}, "watts control accepted"},
		{"refused", func(h *ctlHarness) { h.ctl.errFor = map[string]error{hostile: errors.New("boom " + hostile)} }, "refused"},
		{"snapshot failure", func(h *ctlHarness) { h.ctl.snapErr = errors.New("blip " + hostile) }, "control snapshot"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log.SetOutput(&buf)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			h := newCtlHarness(t, Config{})
			tc.setup(h)
			buf.Reset()

			postControl(t, h.s.Handler(), "application/json", body, "localhost")

			out := buf.String()
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			var hit int
			for _, l := range lines {
				if !strings.Contains(l, "adminui: watts control") {
					t.Errorf("forged or split log line %q in %q", l, out)
				}
				if strings.Contains(l, tc.want) {
					hit++
					if !strings.Contains(l, escaped) {
						t.Errorf("line %q lacks the escaped mRID %q", l, escaped)
					}
				}
			}
			if hit != 1 {
				t.Errorf("%d lines mention %q, want 1: %q", hit, tc.want, out)
			}
		})
	}
}

// Not parallel: it swaps the process-wide log writer.
func TestControlAllLogLinesEscapeDeviceMRIDs(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	h := allHarness(t, "_a\nforged: line", "_b")
	h.ctl.errFor = map[string]error{"_b": errors.New("boom")}
	buf.Reset()

	postAllFrom(t, h.s.Handler(), "203.0.113.9:51234", "application/json", `{"watts":10}`, "localhost")

	out := buf.String()
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if !strings.Contains(l, "adminui: watts control") {
			t.Errorf("forged or split log line %q in %q", l, out)
		}
	}
	if !strings.Contains(out, `_a\nforged: line=`) {
		t.Errorf("ids field lacks the escaped mRID: %q", out)
	}
}
