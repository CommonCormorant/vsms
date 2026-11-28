// rt — RetroTerm-compatible terminal client for VSMS, in Go.
// main.go: entry point, URL parsing, nickname memory, history fetch.
//
// Usage:
//
//	rt [-nick name] [-auth|-Auth] ['https://vsms.gameshiponline.com/rt/?sID=...']
//
// The URL is only used for its host and its sID; the client then speaks
// the same WebSocket protocol as RetroTerm. The nickname is remembered
// in ~/retro/nick (the Go equivalent of the JS client's localStorage
// settings) and reused across sessions, and the session ID is remembered
// the same way in ~/retro/session, so plain `rt` with no URL reconnects
// to the same room; a URL with a new sID replaces the saved one.
// -auth creates a fresh session through the same auth flow as the
// browser auth page (a name, then the exact name again), and prints
// the verify link the page would show so it can be shared with a
// friend, or so the user can copy it and finish in a browser; plain
// `rt` with no session saved does the same instead of erroring, so the
// CLI can auth too. A '<vsms url>/auth2/?token=...' link shared by a
// friend joins with that token instead, once the name it was made for
// is typed. The auth name (the keyword/passphrase) is separate from
// the nickname (the chat display name): it is always typed fresh,
// never a default, never saved.
// Incoming images are saved to ~/retro/imgs/; the receiver answers a
// Y/n prompt first, and the sender picks a file with the /send image
// picker.
package main

import (
	"bufio"
	"bytes"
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

// authRequestPayload / authResponse mirror the server's
// AuthRequestPayload / AuthResponse; verifyRequestPayload /
// verifyResponse mirror VerifyRequestPayload / VerifyResponse.
type authRequestPayload struct {
	Name string `json:"name"`
}

type authResponse struct {
	Token string `json:"token"`
}

type verifyRequestPayload struct {
	Name  string `json:"name"`
	Token string `json:"token"`
}

type verifyResponse struct {
	SessionID string `json:"session_id"`
	Message   string `json:"message"`
}

// postJSON posts a JSON body and decodes a JSON response. On a non-200
// the server's plain-text error is the error, so the user sees what
// the server said.
func postJSON(url string, reqBody, respBody any) error {
	data, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		msg = bytes.TrimSpace(msg)
		if len(msg) == 0 {
			msg = []byte(resp.Status)
		}
		return fmt.Errorf("%s", string(msg))
	}
	return json.NewDecoder(resp.Body).Decode(respBody)
}

// verifyTokenSession verifies a name against a token and returns the
// new session ID. It exits on failure — a wrong name is the user's to
// retry, not the client's to guess at.
func verifyTokenSession(baseURL, name, token string) string {
	var verified verifyResponse
	if err := postJSON(baseURL+"/api/auth/verify", verifyRequestPayload{Name: name, Token: token}, &verified); err != nil {
		fmt.Fprintln(os.Stderr, "auth verify:", err)
		os.Exit(1)
	}
	return verified.SessionID
}

// askTokenName prompts for the auth name — the keyword/passphrase
// the token is made for. It is typed fresh every time, with NO
// default, no matter what -nick says or what ~/retro/nick holds: the
// nickname is a chat display name and has nothing to do with it, and
// the auth name is never saved to a file. Returns "" when stdin is
// not a terminal.
func askTokenName() string {
	if st, err := os.Stdin.Stat(); err == nil && (st.Mode()&os.ModeCharDevice) != 0 {
		fmt.Print("I need a name or keyword or passphrase (don't forget this): ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		return strings.TrimSpace(line)
	}
	return ""
}

// createSession runs the browser auth page's flow from the command
// line: ask for the auth name (step one), request a token for it, ask
// for the exact name again (step two), verify the pair. The auth name
// is separate from the nickname — always asked, never a default,
// never saved. It returns the new session ID and exits on any
// failure — a wrong re-type is the user's to retry, not the client's
// to guess at.
func createSession(baseURL string) string {
	// Step one: always ask, no default. An empty answer is an error
	// here, not a server call.
	name := askTokenName()
	if name == "" {
		fmt.Fprintln(os.Stderr, "Name can't be empty.")
		os.Exit(1)
	}
	var auth authResponse
	if err := postJSON(baseURL+"/api/auth/request", authRequestPayload{Name: name}, &auth); err != nil {
		fmt.Fprintln(os.Stderr, "auth request:", err)
		os.Exit(1)
	}
	// The browser auth page shows this link with a Copy Link button —
	// share it with a friend and they can join with the same token, if
	// they also know the exact name, or copy it and finish the process
	// in a browser. The token is single-use and expires after 90
	// minutes, so the link is temporary.
	fmt.Println("Share link: " + baseURL + "/auth2/?token=" + auth.Token)
	// Step two: the server checks the exact name against the token,
	// so ask for it again — in the auth page's own words. An empty
	// re-type is an error here, not a server call. With no terminal
	// there is nothing to re-type, so the name itself is verified.
	retyped := name
	if st, err := os.Stdin.Stat(); err == nil && (st.Mode()&os.ModeCharDevice) != 0 {
		fmt.Print("Ok. Remember a moment ago you typed something in, do that again: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		retyped = strings.TrimSpace(line)
	}
	if retyped == "" {
		fmt.Fprintln(os.Stderr, "Name can't be empty.")
		os.Exit(1)
	}
	return verifyTokenSession(baseURL, retyped, auth.Token)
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
	var authFlag bool
	flag.BoolVar(&authFlag, "auth", false, "create a new session via the auth flow")
	flag.BoolVar(&authFlag, "Auth", false, "create a new session via the auth flow")
	flag.Parse()

	// Host: from the URL arg when one is given, else the live VSMS
	// domain — this is the only host rt is used with.
	var rawURL, scheme, host, urlSID, urlToken string
	if flag.NArg() >= 1 {
		rawURL = flag.Arg(0)
		u, err := url.Parse(rawURL)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bad url:", err)
			os.Exit(2)
		}
		scheme, host = u.Scheme, u.Host
		urlSID = u.Query().Get("sID")
		urlToken = u.Query().Get("token")
	}
	if host == "" {
		scheme, host = "https", "vsms.gameshiponline.com"
	}
	baseURL := fmt.Sprintf("%s://%s", scheme, host)

	// Session: a URL arg with an sID wins and is remembered in
	// ~/retro/session; otherwise the saved session is reused, so
	// plain `rt` connects straight back to the same room. -auth
	// always creates a fresh session instead, and so does plain `rt`
	// when there is no session to reuse — the CLI can auth too, the
	// same way the browser auth page does. A URL arg that is a shared
	// /auth2/?token= link is verified below, once the name it was made
	// for is typed; it skips the sID logic here, and -auth still wins
	// over it.
	var sID string
	needAuth := authFlag
	if !needAuth && urlToken == "" {
		sID = urlSID
		if sID != "" {
			saveSession(sID)
		} else {
			sID = loadSession()
			if sID == "" {
				needAuth = true
			}
		}
	}

	// Nickname: flag wins, then the remembered file, then ask, then
	// guest. This is only the chat display name — it has nothing to do
	// with the auth name, which the auth flow asks for separately,
	// always with no default.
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

	if urlToken != "" && !authFlag {
		// Join with a friend's shared verify link: ask for the name
		// the token was made for — typed fresh, no default, never
		// the nickname. The server checks the exact name against
		// the token, and the token is single-use.
		name := askTokenName()
		if name == "" {
			fmt.Fprintln(os.Stderr, "Name can't be empty.")
			os.Exit(1)
		}
		sID = verifyTokenSession(baseURL, name, urlToken)
		saveSession(sID)
	} else if needAuth {
		// Create a new session the way the browser auth page does,
		// then remember it like any other session.
		sID = createSession(baseURL)
		saveSession(sID)
	}

	wsScheme := "wss"
	if scheme == "http" {
		wsScheme = "ws"
	}
	wsURL := fmt.Sprintf("%s://%s/api/ws?sID=%s", wsScheme, host, sID)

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
