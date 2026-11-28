package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A rejected WebSocket upgrade must say *why* it was rejected, not just
// "bad handshake": the server answers a plain HTTP status (401 Invalid
// session, 403 bad Origin), and connect must carry that status and the
// server's body into the error.
func TestConnectDialErrorSurfacesHTTPStatus(t *testing.T) {
	// A stand-in for serveWs: reject the upgrade with the same statuses
	// and bodies the live server uses.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") == "" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		http.Error(w, "Invalid session", http.StatusUnauthorized)
	}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/ws?sID=" + testSID

	// Correct Origin (connect sends one): the server answers 401.
	_, _, _, err := connect(wsURL, "tester")
	if err == nil {
		t.Fatal("expected a dial error, got nil")
	}
	if !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("error should carry the HTTP status, got: %v", err)
	}
	if !strings.Contains(err.Error(), "Invalid session") {
		t.Fatalf("error should carry the server body, got: %v", err)
	}
	if !strings.Contains(err.Error(), "bad handshake") {
		t.Fatalf("error should keep gorilla's reason, got: %v", err)
	}
	// The error names the session by its human page URL, never the
	// wss:// dial URL — no human uses a wss:// link.
	if !strings.Contains(err.Error(), "/rt/?sID="+testSID) {
		t.Fatalf("error should carry the human page URL, got: %v", err)
	}
	if strings.Contains(err.Error(), "wss://") || strings.Contains(err.Error(), "ws://") {
		t.Fatalf("error must not show the wss:// dial URL, got: %v", err)
	}
}
