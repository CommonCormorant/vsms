// rt — RetroTerm-compatible terminal client for VSMS, in Go.
// main.go: entry point, URL parsing, nickname memory, history fetch.
//
// Usage:
//
//	rt [-nick name] ['https://vsms.gameshiponline.com/rt/?sID=...']
//
// The URL is only used for its host and its sID; the client then speaks
// the same WebSocket protocol as RetroTerm. The nickname is remembered
// in ~/retro/nick (the Go equivalent of the JS client's localStorage
// settings) and reused across sessions, and the session ID is remembered
// the same way in ~/retro/session, so plain `rt` with no URL reconnects
// to the same room; a URL with a new sID replaces the saved one.
// Incoming images are saved to ~/retro/imgs/; the receiver answers a
// Y/n prompt first, and the sender picks a file with the /send image
// picker.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func nickPath() string { return filepath.Join(homeDir(), "retro", "nick") }
func imgsDir() string  { return filepath.Join(homeDir(), "retro", "imgs") }

// encLevelPath is where the remembered /enc level lives, next to the
// nickname: 0 (or a missing file) means plain IMs, any other number
// is the level /enc last used. /enc 0 turns auto-encryption off.
func encLevelPath() string { return filepath.Join(homeDir(), "retro", "enclevel") }

func loadEncLevel() int {
	b, err := os.ReadFile(encLevelPath())
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func saveEncLevel(n int) {
	if err := os.MkdirAll(filepath.Dir(encLevelPath()), 0o755); err != nil {
		return
	}
	os.WriteFile(encLevelPath(), []byte(strconv.Itoa(n)+"\n"), 0o644)
}

// nightModePath is where the remembered night-mode setting lives:
// "1" means the dark theme is on, "0" means off (light theme). A
// missing file means ON — dark is the default, so Termux stays dark
// as it is now.
func nightModePath() string { return filepath.Join(homeDir(), "retro", "nightmode") }

func loadNightMode() bool {
	b, err := os.ReadFile(nightModePath())
	if err != nil {
		return true
	}
	return strings.TrimSpace(string(b)) != "0"
}

func saveNightMode(on bool) {
	if err := os.MkdirAll(filepath.Dir(nightModePath()), 0o755); err != nil {
		return
	}
	v := "0\n"
	if on {
		v = "1\n"
	}
	os.WriteFile(nightModePath(), []byte(v), 0o644)
}

func loadNick() string {
	b, err := os.ReadFile(nickPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func saveNick(nick string) {
	if err := os.MkdirAll(filepath.Dir(nickPath()), 0o755); err != nil {
		return
	}
	os.WriteFile(nickPath(), []byte(nick+"\n"), 0o644)
}

// sessionPath is where the remembered session ID lives: the Go
// equivalent of the JS client keeping its sID in localStorage, so
// plain `rt` with no URL reconnects to the same room. A URL with a
// new sID replaces the saved one.
func sessionPath() string { return filepath.Join(homeDir(), "retro", "session") }

func loadSession() string {
	b, err := os.ReadFile(sessionPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func saveSession(sID string) {
	if err := os.MkdirAll(filepath.Dir(sessionPath()), 0o755); err != nil {
		return
	}
	os.WriteFile(sessionPath(), []byte(sID+"\n"), 0o644)
}

// randomNames is the pool for /name with no argument, the same idea as
// the JS client's RANDOM_NAMES list.
var randomNames = []string{
	"Pixel", "Comet", "Rogue", "Echo", "Nova", "Juno", "Milo", "Vega",
	"Orion", "Lyra", "Ash", "Iris", "Nox", "Pip", "Rex", "Sable",
	"Wren", "Zed", "Fern", "Hugo", "Ivy", "Jett", "Kai", "Luna",
}

func randomNick() string {
	return randomNames[rand.Intn(len(randomNames))]
}

func main() {
	nickFlag := flag.String("nick", "", "nickname to use")
	flag.Parse()

	// Session: a URL arg with an sID wins and is remembered in
	// ~/retro/session; otherwise the saved session is reused, so
	// plain `rt` connects straight back to the same room. The host
	// comes from the URL when one is given, else the live VSMS
	// domain — this is the only host rt is used with.
	var rawURL, sID, scheme, host string
	if flag.NArg() >= 1 {
		rawURL = flag.Arg(0)
		u, err := url.Parse(rawURL)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bad url:", err)
			os.Exit(2)
		}
		scheme, host = u.Scheme, u.Host
		sID = u.Query().Get("sID")
		if sID != "" {
			saveSession(sID)
		}
	}
	if sID == "" {
		sID = loadSession()
	}
	if sID == "" {
		if rawURL != "" {
			fmt.Fprintln(os.Stderr, "no sID in url (want .../rt/?sID=...)")
		} else {
			fmt.Fprintln(os.Stderr, "usage: rt [-nick name] ['<vsms url>?sID=...']  — uses the saved session when no URL is given")
		}
		os.Exit(2)
	}
	if host == "" {
		scheme, host = "https", "vsms.gameshiponline.com"
	}
	wsScheme := "wss"
	if scheme == "http" {
		wsScheme = "ws"
	}
	wsURL := fmt.Sprintf("%s://%s/api/ws?sID=%s", wsScheme, host, sID)
	baseURL := fmt.Sprintf("%s://%s", scheme, host)

	// Nickname: flag wins, then the remembered file, then ask, then guest.
	nick := *nickFlag
	if nick == "" {
		nick = loadNick()
	}
	if nick == "" {
		// Only ask when stdin is a terminal; otherwise asking would
		// block forever on a pipe with no input.
		if st, err := os.Stdin.Stat(); err == nil && (st.Mode()&os.ModeCharDevice) != 0 {
			fmt.Print("Nickname: ")
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			nick = strings.TrimSpace(line)
		}
	}
	if nick == "" {
		nick = "guest"
	}

	// Connect and run the handshake before the TUI starts, so a failure
	// is a plain error on stderr instead of a torn-down screen.
	c, finalNick, early, err := connect(wsURL, nick)
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect:", err)
		os.Exit(1)
	}
	defer c.close()
	nick = finalNick
	saveNick(nick)
	os.MkdirAll(imgsDir(), 0o755)

	// History for the last 15 minutes, best effort. A failure here is
	// not fatal; the live room still works.
	var history []chatMessage
	if h, err := fetchHistory(baseURL, sID, 15); err == nil {
		history = h
	}

	m := newModel(c, sID, baseURL, nick, early, history)
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	// Forward incoming WebSocket messages into the program.
	go func() {
		for {
			select {
			case cm := <-c.recv:
				p.Send(wsMsg{cm: cm})
			case err := <-c.errCh:
				p.Send(wsErr{err: err})
				return
			}
		}
	}()
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "rt:", err)
		os.Exit(1)
	}
}

// fetchHistory GETs /api/history. The server answers a JSON array of
// chat messages; MAIL| rows are filtered out by the caller, the same
// as the JS client does.
func fetchHistory(baseURL, sID string, minutes int) ([]chatMessage, error) {
	httpClient := &http.Client{Timeout: 5 * time.Second}
	reqURL := fmt.Sprintf("%s/api/history?sID=%s&minutes=%d", baseURL, sID, minutes)
	resp, err := httpClient.Get(reqURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("history: %s", resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var items []chatMessage
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, err
	}
	return items, nil
}
