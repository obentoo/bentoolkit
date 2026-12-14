package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The net-im/telegram-desktop-bin 7.5.3 warning of 2026-12-13 ended in
// "https://github.com/telegramdesktop/tdesktop/relea…": a routed log line was
// cut to the terminal width like a task's tail, and the URL it named could be
// neither opened nor copied. A log line is wrapped instead: every row still
// fits the width, no row ends in the ellipsis, and the rows joined back hold
// the whole URL, in the live frame and in the released one alike.
func TestModelLogLineWrapsInsteadOfCutting(t *testing.T) {
	const uri = "https://github.com/telegramdesktop/tdesktop/releases/download/v7.5.3/td-setup-linux-x64-7.5.3.tar.xz"
	text := "net-im/telegram-desktop-bin-7.5.3: upstream has not published td-setup-linux-x64-7.5.3.tar.xz yet: " + uri +
		" answers HTTP 404"
	for _, released := range []bool{false, true} {
		for _, size := range []struct{ w, h int }{{80, 24}, {40, 24}} {
			var m tea.Model = newModel()
			m, _ = m.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
			m, _ = m.Update(LogMsg{Level: "warn", Text: text})
			if released {
				m, _ = m.Update(releaseMsg{})
			}
			rows := strings.Split(stripANSI(m.View()), "\n")
			for _, r := range rows {
				if wd := ansi.StringWidth(r); wd > size.w-1 {
					t.Errorf("released=%v %dx%d: row is %d cells, want <= %d: %q", released, size.w, size.h, wd, size.w-1, r)
				}
				if strings.HasSuffix(r, "…") {
					t.Errorf("released=%v %dx%d: a log row was cut: %q", released, size.w, size.h, r)
				}
			}
			if joined := strings.Join(rows, ""); !strings.Contains(joined, uri) {
				t.Errorf("released=%v %dx%d: the URL is not whole across the wrapped rows:\n%s",
					released, size.w, size.h, strings.Join(rows, "\n"))
			}
		}
	}
}

// A task's tail is still cut, not wrapped: only routed log lines changed.
func TestModelTailLineStillCut(t *testing.T) {
	rows := s092Frame(40, 10,
		TaskStartMsg{ID: "p1", Label: "dev-go/x"},
		TaskLineMsg{ID: "p1", Text: strings.Repeat("y", 100), EOL: true},
	)
	cut := false
	for _, r := range rows {
		if strings.Contains(r, "yyy") && strings.HasSuffix(r, "…") {
			cut = true
		}
	}
	if !cut {
		t.Errorf("the long tail line was not cut with the ellipsis:\n%s", strings.Join(rows, "\n"))
	}
}
