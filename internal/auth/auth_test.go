package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// memListener is an in-memory net.Listener using net.Pipe so OAuth loopback tests
// do not require TCP socket permissions in restricted sandboxes.
type memListener struct {
	addr   net.Addr
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newMemListener() *memListener {
	return &memListener{
		addr:   &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 54321},
		conns:  make(chan net.Conn, 4),
		closed: make(chan struct{}),
	}
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *memListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *memListener) Addr() net.Addr { return l.addr }

func (l *memListener) Dial() (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		_ = client.Close()
		_ = server.Close()
		return nil, net.ErrClosed
	}
}

func TestCustomCredentialsOverride(t *testing.T) {
	tokenPath := filepath.Join(t.TempDir(), "token.json")

	mgrDefault := NewManager(tokenPath, "", "", nil)
	if mgrDefault.oauthConfig.ClientID != defaultClientID || mgrDefault.oauthConfig.ClientSecret != defaultClientSecret {
		t.Fatalf("expected default credentials, got id=%q secret=%q", mgrDefault.oauthConfig.ClientID, mgrDefault.oauthConfig.ClientSecret)
	}
	if len(mgrDefault.oauthConfig.Scopes) != 1 || mgrDefault.oauthConfig.Scopes[0] != driveFileScope {
		t.Fatalf("unexpected scopes: %v", mgrDefault.oauthConfig.Scopes)
	}

	mgrCustom := NewManager(tokenPath, "custom-id", "custom-secret", nil)
	if mgrCustom.oauthConfig.ClientID != "custom-id" || mgrCustom.oauthConfig.ClientSecret != "custom-secret" {
		t.Fatalf("expected custom credentials, got id=%q secret=%q", mgrCustom.oauthConfig.ClientID, mgrCustom.oauthConfig.ClientSecret)
	}
}

func TestMissingCredentialsRejected(t *testing.T) {
	mgr := NewManager(filepath.Join(t.TempDir(), "token.json"), "", "", nil)
	if mgr.CredentialsConfigured() {
		t.Fatal("expected placeholder credentials to be reported as missing")
	}
	browserOpened := false
	err := mgr.StartLoginFlow(context.Background(), func(string) error {
		browserOpened = true
		return nil
	})
	if !errors.Is(err, ErrMissingCredentials) {
		t.Fatalf("expected ErrMissingCredentials, got %v", err)
	}
	if browserOpened {
		t.Fatal("browser must not be opened when credentials are missing")
	}

	mgr.UpdateCredentials("cid.apps.googleusercontent.com", "csec")
	if !mgr.CredentialsConfigured() {
		t.Fatal("expected custom credentials to be accepted")
	}

	mgr.UpdateCredentials("REPLACE_WITH_CLIENT_ID", "csec")
	if mgr.CredentialsConfigured() {
		t.Fatal("expected placeholder client id to be rejected")
	}
}

func TestSaveLoadAndInvalidGrant(t *testing.T) {
	tokenPath := filepath.Join(t.TempDir(), "token.json")
	tok := &oauth2.Token{
		AccessToken:  "access-123",
		RefreshToken: "refresh-456",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(time.Hour).Round(time.Second),
	}

	if err := saveToken(tokenPath, tok, "user@example.com"); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
	if _, err := os.Stat(tokenPath + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("expected .tmp file cleaned up, got err=%v", err)
	}

	mgr := NewManager(tokenPath, "cid", "csec", nil)
	if !mgr.IsLoggedIn() {
		t.Fatal("expected IsLoggedIn=true after loading token.json")
	}
	if mgr.AccountEmail() != "user@example.com" {
		t.Fatalf("expected email user@example.com, got %q", mgr.AccountEmail())
	}

	mgr.HandleInvalidGrant()
	if mgr.IsLoggedIn() {
		t.Fatal("expected IsLoggedIn=false after HandleInvalidGrant")
	}
	if mgr.AccountEmail() != "" {
		t.Fatalf("expected empty email after HandleInvalidGrant, got %q", mgr.AccountEmail())
	}
	if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
		t.Fatalf("expected token.json removed after HandleInvalidGrant, got err=%v", err)
	}
}

func TestPendingFilesQueue(t *testing.T) {
	mgr := NewManager(filepath.Join(t.TempDir(), "token.json"), "", "", nil)
	mgr.EnqueuePendingFile(`C:\docs\a.docx`)
	mgr.EnqueuePendingFile(`C:\docs\b.xlsx`)

	files := mgr.DrainPendingFiles()
	if len(files) != 2 || files[0] != `C:\docs\a.docx` || files[1] != `C:\docs\b.xlsx` {
		t.Fatalf("unexpected pending files: %v", files)
	}
	if second := mgr.DrainPendingFiles(); len(second) != 0 {
		t.Fatalf("expected drained queue to be empty, got %v", second)
	}
}

func TestLoopbackLoginFlow(t *testing.T) {
	ln := newMemListener()

	mockHTTPClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			b, _ := json.Marshal(map[string]any{
				"access_token":  "new-access",
				"refresh_token": "new-refresh",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(b)),
			}, nil
		}),
	}

	var logBuf bytes.Buffer
	testLogger := slog.New(slog.NewTextHandler(&logBuf, nil))

	tokenPath := filepath.Join(t.TempDir(), "token.json")
	mgr := NewManager(tokenPath, "test-id", "super-secret-value", testLogger)
	mgr.oauthConfig.Endpoint = oauth2.Endpoint{
		AuthURL:  "https://accounts.google.com/o/oauth2/auth",
		TokenURL: "https://oauth2.mock/token",
	}
	mgr.listenFn = func(_, _ string) (net.Listener, error) {
		return ln, nil
	}
	mgr.fetchEmailFn = func(_ context.Context, _ *oauth2.Config, _ *oauth2.Token) (string, error) {
		return "alice@example.com", nil
	}

	callbackTriggered := false
	mgr.SetOnLoginSuccess(func() {
		callbackTriggered = true
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	ctx = context.WithValue(ctx, oauth2.HTTPClient, mockHTTPClient)
	defer cancel()

	var capturedAuthURL string
	err := mgr.StartLoginFlow(ctx, func(authURL string) error {
		capturedAuthURL = authURL
		u, err := url.Parse(authURL)
		if err != nil {
			return err
		}
		redirectURI := u.Query().Get("redirect_uri")
		state := u.Query().Get("state")

		callbackClient := &http.Client{
			Transport: &http.Transport{
				DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
					return ln.Dial()
				},
			},
		}
		go func() {
			resp, err := callbackClient.Get(redirectURI + "?code=auth-code-xyz&state=" + url.QueryEscape(state))
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	})
	if err != nil {
		t.Fatalf("StartLoginFlow: %v", err)
	}

	if !mgr.IsLoggedIn() || mgr.AccountEmail() != "alice@example.com" {
		t.Fatalf("expected logged in as alice@example.com, loggedIn=%v email=%q", mgr.IsLoggedIn(), mgr.AccountEmail())
	}
	if !callbackTriggered {
		t.Fatal("expected onLoginSuccess callback to run")
	}
	if _, err := os.Stat(tokenPath); err != nil {
		t.Fatalf("expected token.json persisted: %v", err)
	}

	u, err := url.Parse(capturedAuthURL)
	if err != nil {
		t.Fatalf("parse capturedAuthURL: %v", err)
	}
	q := u.Query()
	if q.Get("response_type") != "code" {
		t.Fatalf("expected response_type=code, got %q", q.Get("response_type"))
	}
	if q.Get("client_id") != "test-id" {
		t.Fatalf("expected client_id=test-id, got %q", q.Get("client_id"))
	}
	if q.Get("redirect_uri") == "" {
		t.Fatal("expected non-empty redirect_uri")
	}
	if q.Get("scope") != driveFileScope {
		t.Fatalf("expected scope=%q, got %q", driveFileScope, q.Get("scope"))
	}
	if q.Get("access_type") != "offline" {
		t.Fatalf("expected access_type=offline, got %q", q.Get("access_type"))
	}

	logged := logBuf.String()
	if !strings.Contains(logged, "response_type=code") || !strings.Contains(logged, "client_id=test-id") {
		t.Fatalf("expected auth_url query params in log, got:\n%s", logged)
	}
	if strings.Contains(logged, "super-secret-value") {
		t.Fatalf("client_secret leaked into log:\n%s", logged)
	}
}
