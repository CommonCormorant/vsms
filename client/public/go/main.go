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
// Auth is a two-run flow mirroring the browser's two pages. Run 1
// (no session saved, or -auth/-Auth) asks for the auth name, requests
// a token, saves the verify link to ~/retro/verify, prints it so it
// can be copied or finished in a browser, and exits. Run 2 (plain
// `rt` with a verify file saved) loads the token from that file, asks
// for the name again, verifies, and on success the server gives a
// session: rt removes ~/retro/verify and saves the session to
// ~/retro/session instead. A '<vsms url>/auth2/?token=...' link shared
// by a friend joins with that token instead, once the name it was made
// for is typed. The auth name (the keyword/passphrase) is separate from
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

// verifyPath is where the saved verify link lives: the CLI equivalent
// of the browser carrying the token from part 1 to part 2 in the link
// URL. Run 1 writes the full link here; Run 2 reads the token back
// from it, verifies, and removes it once the server gives a session.
func verifyPath() string { return filepath.Join(homeDir(), "retro", "verify") }

func loadVerify() string {
	b, err := os.ReadFile(verifyPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func saveVerify(link string) {
	if err := os.MkdirAll(filepath.Dir(verifyPath()), 0o755); err != nil {
		return
	}
	os.WriteFile(verifyPath(), []byte(link+"\n"), 0o644)
}

func removeVerify() {
	os.Remove(verifyPath())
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

// freshSessionWait is the pause after a fresh verify before the
// first WebSocket dial. The server validates a session with
// UPDATE sessions SET last_seen_at = NOW() WHERE session_id = ?
// and counts rows *changed* (its MySQL DSN has no
// clientFoundRows=true), while last_seen_at is second-precision —
// so a dial landing in the same wall-clock second as the verify's
// INSERT changes nothing, the server judges the brand-new session
// invalid, and answers 401 "Invalid session". The browser never
// hits this: its redirect + page load + JS startup push its dial
// into a later second. A fixed 1.1s always crosses a second
// boundary, so the dial lands in a new second and validates. This
// is a wait, not a retry: the dial still happens exactly once, and
// it applies only to freshly verified sessions — a saved session
// reconnecting later needs no wait.
const freshSessionWait = 1100 * time.Millisecond

// waitForFreshSession pauses after a fresh verify so the first dial
// lands in a later second than the server's INSERT (see
// freshSessionWait). Call it on the fresh-verify paths only.
func waitForFreshSession() {
	time.Sleep(freshSessionWait)
}

// verifyTokenSession verifies a name against a token and returns the
// new session ID. It returns the error instead of exiting, so the
// caller can tell a dead token from a mistyped name: the server
// says "Token expired" for a token that is gone for good, and
// "Invalid name or token" when the pair simply does not match.
func verifyTokenSession(baseURL, name, token string) (string, error) {
	var verified verifyResponse
	if err := postJSON(baseURL+"/api/auth/verify", verifyRequestPayload{Name: name, Token: token}, &verified); err != nil {
		return "", err
	}
	return verified.SessionID, nil
}

// failVerify prints a verify failure and exits. A token the server
// says is expired is dead — the saved link can never succeed, so it
// is removed (only when it came from ~/retro/verify) and the user is
// told to start fresh instead of retrying a dead token forever.
// "Invalid name or token" may just be a mistyped name, so the link
// is kept for a retry — but the name may also be right and the link
// stale, so the hint says how to get a fresh one.
func failVerify(err error, fromFile bool) {
	msg := err.Error()
	fmt.Fprintln(os.Stderr, "auth verify:", msg)
	if strings.Contains(msg, "Token expired") {
		if fromFile {
			removeVerify()
		}
		fmt.Fprintln(os.Stderr, "That link is dead — run ./rt -auth for a fresh link.")
	} else if strings.Contains(msg, "Invalid name or token") {
		fmt.Fprintln(os.Stderr, "If that name is the one you used when the link was made, the link may be stale — run ./rt -auth for a fresh link.")
	}
	os.Exit(1)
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

// createVerifyLink is Run 1 of the two-run auth flow: ask for the
// auth name, request a token for it, and save the verify link to
// ~/retro/verify so a later run (or a browser) can finish it. It
// prints the link so it can be copied, tells the user what to do
// next, and exits — it does NOT verify, connect, or ask for a
// nickname in this run. A fresh auth discards the old session, so the
// next run completes the verify instead of reconnecting to the old
// room: a saved session never wins over a pending verify file.
func createVerifyLink(baseURL string) {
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
	link := baseURL + "/auth2/?token=" + auth.Token
	saveVerify(link)
	os.Remove(sessionPath())
	// The browser auth page shows this link with a Copy Link button —
	// share it with a friend and they can join with the same token, if
	// they also know the exact name, or copy it and finish the process
	// in a browser. The token is single-use and expires after 90
	// minutes, so the link is temporary.
	fmt.Println("Share link: " + link)
	fmt.Println("Run ./rt again and enter the name to join, or open the link in a browser.")
	os.Exit(0)
}

// completeVerify is Run 2 of the two-run auth flow: load the token
// from ~/retro/verify, ask for the auth name again (the remembered
// token — Auth2 behavior), and verify the pair. On success the server
// gives a session, so rt removes ~/retro/verify and saves the session
// to ~/retro/session instead, and returns the session ID. On failure
// the verify file is KEPT — the server only deletes the token on
// success — so the user can retry with the right name.
func completeVerify(baseURL string) string {
	link := strings.TrimSpace(loadVerify())
	var token, verifyBase string
	if u, err := url.Parse(link); err == nil && u.Query().Get("token") != "" {
		token = u.Query().Get("token")
		if u.Host != "" {
			sch := u.Scheme
			if sch == "" {
				sch = "https"
			}
			verifyBase = sch + "://" + u.Host
		}
	} else if link != "" && !strings.ContainsAny(link, " :/?#") {
		// A bare token, no link around it.
		token = link
	}
	if token == "" {
		fmt.Fprintln(os.Stderr, "Saved verify link is invalid.")
		removeVerify()
		os.Exit(1)
	}
	if verifyBase == "" {
		verifyBase = baseURL
	}
	name := askTokenName()
	if name == "" {
		fmt.Fprintln(os.Stderr, "Name can't be empty.")
		os.Exit(1)
	}
	sID, err := verifyTokenSession(verifyBase, name, token)
	if err != nil {
		failVerify(err, true)
	}
	waitForFreshSession()
	removeVerify()
	saveSession(sID)
	return sID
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

	// Session, in precedence order. Auth is a two-run flow mirroring
	// the browser's two pages: Run 1 (no session, or -auth/-Auth)
	// creates a verify link in ~/retro/verify and exits; Run 2 (a
	// verify link saved) completes it and the server gives a session.
	// The nickname is only determined after this, when actually
	// about to connect, so Run 1 never prompts for one.
	// -auth/-Auth wins over everything: it means "fresh session".
	// A pending verify file wins over a saved session: it is an
	// unfinished auth the user started, and a stale session must
	// never silently reconnect them to the old room instead of
	// finishing it — or after a failed verify, which reads as a lie.
	var sID string
	if authFlag {
		// Run 1: a fresh verify link, overwriting any saved one.
		createVerifyLink(baseURL)
	} else if urlSID != "" {
		// A URL with an sID wins and is remembered in ~/retro/session.
		// An explicit session supersedes any pending verify link.
		sID = urlSID
		saveSession(sID)
		removeVerify()
	} else if urlToken != "" {
		// Join with a friend's shared verify link: ask for the name
		// the token was made for — typed fresh, no default, never
		// the nickname. The server checks the exact name against
		// the token, and the token is single-use. This path does NOT
		// use ~/retro/verify, and a session it creates supersedes
		// any pending verify link.
		name := askTokenName()
		if name == "" {
			fmt.Fprintln(os.Stderr, "Name can't be empty.")
			os.Exit(1)
		}
		var err error
		sID, err = verifyTokenSession(baseURL, name, urlToken)
		if err != nil {
			failVerify(err, false)
		}
		waitForFreshSession()
		saveSession(sID)
		removeVerify()
	} else if loadVerify() != "" {
		// Run 2: a verify link is saved — complete it.
		sID = completeVerify(baseURL)
	} else if s := loadSession(); s != "" {
		// The saved session: plain `rt` connects straight back to
		// the same room.
		sID = s
	} else {
		// Nothing saved: Run 1, create a verify link.
		createVerifyLink(baseURL)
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
