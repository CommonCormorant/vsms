package main

import (
	"strings"
	"testing"
)

const testSID = "0df5fe7e4156873f24305f11ff1aab688fa8f6562fe594754dc0c5256b97e49e"
const testBase = "https://vsms.gameshiponline.com"

func testModel() *model {
	m := newModel(nil, testSID, testBase, "tester", nil, nil)
	m.width = 80
	m.height = 24
	m.ready = true
	m.layout()
	return &m
}

func shareURL() string { return testBase + "/rt/?sID=" + testSID }

// The share link must be exactly one stored line: the raw URL, no
// "Share link: " prefix, no styling, no embedded newline. A split
// URL pastes back with newlines in the middle, which is why the
// browser treated it as a search.
func checkShareLink(t *testing.T, m *model, input string) {
	t.Helper()
	before := len(m.lines)
	m.handleInput(input)
	added := m.lines[before:]
	if len(added) != 1 {
		t.Fatalf("%s: added %d line(s), want exactly 1: %q", input, len(added), added)
	}
	if got := added[0]; got != shareURL() {
		t.Fatalf("%s: stored line = %q, want raw URL %q", input, got, shareURL())
	}
	if strings.Contains(added[0], "\n") {
		t.Fatalf("%s: stored line contains a newline", input)
	}
	if strings.Contains(added[0], "Share link:") {
		t.Fatalf("%s: stored line still has the prefix", input)
	}
	if strings.Contains(added[0], "\x1b") {
		t.Fatalf("%s: stored line contains ANSI codes", input)
	}
}

func TestShareLinkPlus(t *testing.T) {
	checkShareLink(t, testModel(), "+")
}

func TestShareLinkInvite(t *testing.T) {
	checkShareLink(t, testModel(), "/invite")
}

// At a width the URL fits, the rendered frame holds the whole URL
// intact on one line.
func TestShareLinkWideRender(t *testing.T) {
	m := testModel()
	m.width = 120
	m.layout()
	m.handleInput("+")
	if view := m.View(); !strings.Contains(view, shareURL()) {
		t.Fatalf("width 120: full URL not present in View() output")
	}
}

// addLine still wraps ordinary long chat lines normally.
func TestAddLineStillWraps(t *testing.T) {
	m := testModel()
	long := strings.Repeat("word ", 30) // 150 chars, no URL
	before := len(m.lines)
	m.addLine(styleSys.Render(long))
	if got := len(m.lines) - before; got < 2 {
		t.Fatalf("addLine: long chat line added %d line(s), want it wrapped into 2+", got)
	}
}
