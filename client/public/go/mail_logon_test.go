package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// forceColor makes lipgloss render ANSI (bold included) in tests,
// where there is no TTY and it would otherwise strip all styling.
// Restored when the test ends.
func forceColor(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

// isGuestNick: "guest" exactly, or "guest_N" for any number.
func TestIsGuestNick(t *testing.T) {
	cases := []struct {
		nick string
		want bool
	}{
		{"guest", true},
		{"guest_1", true},
		{"guest_2", true},
		{"guest_42", true},
		{"guest_0", true},
		{"guest_", false},
		{"guestx", false},
		{"guest_1x", false},
		{"guest__1", false},
		{"guest_1_2", false},
		{"cc", false},
		{"", false},
		{"Guest", false},
		{"guestly", false},
	}
	for _, tc := range cases {
		if got := isGuestNick(tc.nick); got != tc.want {
			t.Errorf("isGuestNick(%q) = %v, want %v", tc.nick, got, tc.want)
		}
	}
}

// guestNote: two lines, exact text. Only the instruction line is
// bold; the /name line is plain.
func TestGuestNote(t *testing.T) {
	forceColor(t)
	m := model{viewport: viewport.New(80, 20)}
	m.guestNote()
	if len(m.lines) != 2 {
		t.Fatalf("guestNote produced %d lines, want 2: %q", len(m.lines), m.lines)
	}
	// Line 1: bold ANSI around the exact text.
	if !strings.Contains(m.lines[0], "Please identify yourself:-") {
		t.Errorf("line 1 = %q, want it to contain 'Please identify yourself:-'", m.lines[0])
	}
	if !strings.Contains(m.lines[0], "\x1b[1m") && !strings.Contains(m.lines[0], "\x1b[1;") {
		t.Errorf("line 1 = %q, want a bold ANSI escape", m.lines[0])
	}
	// Line 2: plain, exact text, no bold ANSI.
	if !strings.Contains(m.lines[1], "/name your_name") {
		t.Errorf("line 2 = %q, want it to contain '/name your_name'", m.lines[1])
	}
	if strings.Contains(m.lines[1], "\x1b[1m") || strings.Contains(m.lines[1], "\x1b[1;") {
		t.Errorf("line 2 = %q, want no bold ANSI escape", m.lines[1])
	}
}

// Update(logonMsg) for a guest nickname shows the identify note.
func TestLogonMsgGuest(t *testing.T) {
	forceColor(t)
	m := model{myNick: "guest", viewport: viewport.New(80, 20)}
	updated, _ := m.Update(logonMsg{})
	um, ok := updated.(model)
	if !ok {
		t.Fatalf("Update returned %T, want model", updated)
	}
	joined := strings.Join(um.lines, "\n")
	if !strings.Contains(joined, "Please identify yourself:-") {
		t.Errorf("logon as guest lines = %q, want the identify note", joined)
	}
	if !strings.Contains(joined, "/name your_name") {
		t.Errorf("logon as guest lines = %q, want the /name line", joined)
	}
}

// /nick is a recognised slash command, like /name.
func TestNickIsSlashCommand(t *testing.T) {
	if !isSlashCommand("/nick") {
		t.Error("isSlashCommand(\"/nick\") = false, want true")
	}
	if !isSlashCommand("/name") {
		t.Error("isSlashCommand(\"/name\") = false, want true")
	}
}

// Init must return a command (the heartbeat batch plus the logon
// trigger). The batch is not executed here: the tick arm sleeps 30s.
func TestInitReturnsCmd(t *testing.T) {
	m := model{}
	if cmd := m.Init(); cmd == nil {
		t.Error("Init returned nil")
	}
	var _ tea.Cmd = m.Init()
}
