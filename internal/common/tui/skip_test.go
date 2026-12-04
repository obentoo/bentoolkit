package tui

import (
	"bytes"
	"strings"
	"testing"
)

// A skipped task leaves a neutral "–" row, never the ✗ of a failure.
func TestModelSkippedRowIsNeutral(t *testing.T) {
	rows := s092Frame(120, 24,
		BatchStartMsg{Total: 1},
		TaskStartMsg{ID: "p1", Label: "dev-util/foo"},
		TaskDoneMsg{ID: "p1", Skipped: true, Summary: "obsolete pending entry: overlay already at 1.0 (target 1.0)"},
	)
	var row string
	for _, r := range rows {
		if strings.Contains(r, "dev-util/foo") {
			row = r
		}
	}
	if !strings.HasPrefix(row, glyphSkip+" dev-util/foo — obsolete pending entry") {
		t.Errorf("skipped row = %q, want it to start with %q", row, glyphSkip)
	}
}

// TaskSkippedWithHint reaches a SkipReporter as a skip and any other reporter
// as a successful TaskDone, since a skip is not a failure.
func TestTaskSkippedWithHint(t *testing.T) {
	var sink recordingSink
	TaskSkippedWithHint(newTeaReporter(&sink), "p1", "pruned", "")
	if msg, ok := sink.msgs[0].(TaskDoneMsg); !ok || !msg.Skipped || msg.Summary != "pruned" {
		t.Errorf("tea reporter got %+v, want a skipped TaskDoneMsg", sink.msgs[0])
	}

	var buf bytes.Buffer
	TaskSkippedWithHint(newPlainReporter(&buf, 0), "p2", "pruned", "")
	if !strings.Contains(buf.String(), "[p2] SKIP pruned") {
		t.Errorf("plain reporter wrote %q, want a SKIP line", buf.String())
	}

	rec := &recordingReporter{}
	TaskSkippedWithHint(rec, "p3", "pruned", "")
	if ev := rec.snapshot(); len(ev) != 1 || ev[0].Kind != "TaskDone" || !ev[0].OK {
		t.Errorf("a reporter without skips got %+v, want one successful TaskDone", ev)
	}
}
