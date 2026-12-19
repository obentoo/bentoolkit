package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestFrameSafe(t *testing.T) {
	const esc = "\x1b"
	cases := []struct{ name, in, want string }{
		{"plain text is returned as is", "downloading foo-1.0.tar.xz", "downloading foo-1.0.tar.xz"},
		{"newlines are kept", "a\nb", "a\nb"},
		{"SGR colour is kept", esc + "[32m*" + esc + "[0m ok", esc + "[32m*" + esc + "[0m ok"},
		{"SGR with colon sub-parameters is kept", esc + "[38:5:208mx", esc + "[38:5:208mx"},
		{"cursor up is dropped", esc + "[3A" + esc + "[2Kprogress 50%", "progress 50%"},
		{"bare cursor up is dropped", esc + "[Ax", "x"},
		{"cursor position is dropped", esc + "[1;1Hx", "x"},
		{"private-mode m is not SGR", esc + "[?25mx", "x"},
		{"hide cursor is dropped", esc + "[?25lx" + esc + "[?25h", "x"},
		{"OSC title ended by BEL is dropped", esc + "]0;title\x07x", "x"},
		{"OSC hyperlink ended by ST is dropped", esc + "]8;;https://e.x" + esc + "\\link" + esc + "]8;;" + esc + "\\", "link"},
		{"two-byte escape is dropped", esc + "7x" + esc + "8", "x"},
		{"reverse index is dropped", esc + "Mx", "x"},
		{"carriage return, backspace and BEL are dropped", "a\rb\bc\x07", "abc"},
		{"tab becomes one space", "a\tb", "a b"},
		{"C1 CSI is dropped", "a\u009b3Ab", "a3Ab"},
		{"DEL is dropped", "a\x7fb", "ab"},
		{"trailing lone ESC is dropped", "x" + esc, "x"},
		{"unterminated CSI is dropped", "x" + esc + "[12", "x"},
		{"unicode is kept", "✓ café → 日本", "✓ café → 日本"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := frameSafe(tc.in); got != tc.want {
				t.Errorf("frameSafe(%q) = %q; want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestModel_ChildCursorMovesNeverReachTheFrame pins the 2026-12-14 defect: a
// child's progress bar redrawn with ESC [ n A moved the cursor up inside the
// live region, the next redraw started above it and erased the validation plan
// printed before. Every text that reaches the frame from outside (tail line,
// live line, log, stage, summary) must carry no cursor control.
func TestModel_ChildCursorMovesNeverReachTheFrame(t *testing.T) {
	const up = "\x1b[3A\x1b[2K"
	var m tea.Model = newModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, msg := range []tea.Msg{
		BatchStartMsg{Total: 2},
		TaskStartMsg{ID: "a", Label: "cat/a" + up},
		TaskStageMsg{ID: "a", Stage: "fetch" + up},
		TaskLineMsg{ID: "a", Text: up + "committed line", EOL: true},
		TaskLineMsg{ID: "a", Text: up + "progress 50%", EOL: false},
		LogMsg{Level: "info", Text: up + "downloaded 1 distfile"},
		TaskStartMsg{ID: "b", Label: "cat/b"},
		TaskDoneMsg{ID: "b", OK: false, Summary: up + "WAIT", Hint: up + "retry"},
	} {
		m, _ = m.Update(msg)
	}
	frames := []string{m.View()}
	m, _ = m.Update(BatchDoneMsg{Summary: up + "done"})
	m, _ = m.Update(releaseMsg{})
	frames = append(frames, m.View())
	for i, frame := range frames {
		if strings.Contains(frame, "\x1b[3A") || strings.Contains(frame, "\x1b[2K") {
			t.Errorf("frame %d carries a cursor control:\n%q", i, frame)
		}
	}
	for _, want := range []string{"committed line", "progress 50%", "downloaded 1 distfile"} {
		if !strings.Contains(frames[0], want) {
			t.Errorf("live frame lost %q:\n%s", want, stripANSI(frames[0]))
		}
	}
}
