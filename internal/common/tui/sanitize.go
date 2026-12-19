package tui

import "strings"

// frameSafe returns text with every terminal control removed except SGR
// (colour and style, ESC [ … m), so a string drawn inside the live region
// cannot move the cursor.
//
// The region is redrawn by moving the cursor up as many rows as the last frame
// counted. A child's progress bar that redraws itself with ESC [ n A (pip, uv,
// cargo and others do) moved the cursor up inside the frame, so the next redraw
// started above the region and erased what was printed before it: on
// 2026-12-14 a --check --llm lost the last lines of its validation plan and its
// confirmation prompt that way. Dropped: every other CSI sequence, OSC, DCS,
// SOS, PM and APC strings, two-byte escapes, C1 controls, DEL and every C0
// control but "\n" (rows are split on it). A tab becomes one space, because the
// width the frame is cut to counts it as zero columns while the terminal
// advances to the next tab stop.
func frameSafe(text string) string {
	if !needsSanitizing(text) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	rs := []rune(text)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\n':
			b.WriteRune(r)
		case r == '\t':
			b.WriteByte(' ')
		case r == 0x1b:
			i = skipEscape(rs, i, &b)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			// C0 (bar "\n" and "\t"), DEL and C1 controls: dropped.
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// needsSanitizing reports whether text holds any rune frameSafe would change,
// so the common case (plain text) costs no allocation.
func needsSanitizing(text string) bool {
	for _, r := range text {
		if r == '\n' {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

// skipEscape consumes the escape sequence starting at rs[i] (an ESC), writes it
// to b only when it is an SGR sequence, and returns the index of its last rune.
func skipEscape(rs []rune, i int, b *strings.Builder) int {
	if i+1 >= len(rs) {
		return i
	}
	switch rs[i+1] {
	case '[':
		// CSI: parameter bytes 0x30–0x3F, intermediate bytes 0x20–0x2F, one
		// final byte 0x40–0x7E.
		j := i + 2
		for j < len(rs) && rs[j] >= 0x30 && rs[j] <= 0x3f {
			j++
		}
		params := string(rs[i+2 : j])
		for j < len(rs) && rs[j] >= 0x20 && rs[j] <= 0x2f {
			j++
		}
		if j >= len(rs) {
			return len(rs) - 1
		}
		if rs[j] >= 0x40 && rs[j] <= 0x7e {
			if rs[j] == 'm' && isSGRParams(params) {
				b.WriteString(string(rs[i : j+1]))
			}
			return j
		}
		// A malformed CSI ends at the first byte outside the grammar; drop
		// what was read and let that byte be judged on its own.
		return j - 1
	case ']', 'P', 'X', '^', '_':
		// OSC, DCS, SOS, PM, APC: a string ended by BEL (OSC only) or ST (ESC \).
		for j := i + 2; j < len(rs); j++ {
			if rs[j] == 0x07 && rs[i+1] == ']' {
				return j
			}
			if rs[j] == 0x1b && j+1 < len(rs) && rs[j+1] == '\\' {
				return j + 1
			}
		}
		return len(rs) - 1
	default:
		// A two-byte escape (ESC 7, ESC M, ESC c, …).
		return i + 1
	}
}

// isSGRParams reports whether params is a plain SGR parameter list: digits,
// ";" and ":" only, so a private-marker sequence (ESC [ ? … m) is not kept.
func isSGRParams(params string) bool {
	for _, r := range params {
		if (r < '0' || r > '9') && r != ';' && r != ':' {
			return false
		}
	}
	return true
}
