//go:build windows

package auth

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// Compile-time embedded credentials overridable via -ldflags.
var (
	defaultClientID     = "REPLACE_WITH_CLIENT_ID"
	defaultClientSecret = "REPLACE_WITH_CLIENT_SECRET"
)

// ErrMissingCredentials is returned when the binary was built without real OAuth
// credentials and the user did not provide custom ones in config.json. Opening the
// browser in that state only leads to Google's "Error 401: invalid_client" page.
var ErrMissingCredentials = errors.New("credenciales OAuth no configuradas: compilá con -X go2drive/internal/auth.defaultClientID/defaultClientSecret o definí custom_client_id/custom_client_secret en config.json")

// isPlaceholder reports whether an embedded/client credential was left unset.
func isPlaceholder(value string) bool {
	v := strings.TrimSpace(value)
	return v == "" || strings.HasPrefix(v, "REPLACE_WITH_")
}

// resolveCredentials picks the custom credentials when provided, falling back to the
// compile-time embedded ones (SPEC.md §8).
func resolveCredentials(customClientID, customClientSecret string) (string, string) {
	clientID := defaultClientID
	clientSecret := defaultClientSecret
	if strings.TrimSpace(customClientID) != "" {
		clientID = strings.TrimSpace(customClientID)
	}
	if strings.TrimSpace(customClientSecret) != "" {
		clientSecret = strings.TrimSpace(customClientSecret)
	}
	return clientID, clientSecret
}

// The callback page is served by the loopback OAuth listener, so the logo has to
// travel with the binary: it is inlined as SVG markup (vector, sharp at any DPI)
// and as a base64 data URI for the tab favicon.
//
//go:embed assets/logo.svg
var logoMarkup string

var logoFavicon = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(logoMarkup))

const (
	driveFileScope = "https://www.googleapis.com/auth/drive.file"
)

// Manager handles the OAuth 2.0 lifecycle: config, token storage, login flow,
// and construction of authenticated Drive clients.
type Manager struct {
	mu           sync.RWMutex
	tokenPath    string
	token        *oauth2.Token
	accountEmail string
	oauthConfig  *oauth2.Config
	logger       *slog.Logger

	// login state coordination (prevents concurrent OAuth tabs/servers)
	loginMu         sync.Mutex
	loginInProgress bool
	onLoginSuccess  func()

	// onboarding: pending files waiting for auth completion
	pendingMu    sync.Mutex
	pendingFiles []string

	// test hooks
	fetchEmailFn func(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token) (string, error)
	listenFn     func(network, address string) (net.Listener, error)
}

// NewManager creates an auth manager. customClientID/customClientSecret override compiled defaults
// if non-empty, per SPEC.md §8.
func NewManager(tokenPath string, customClientID, customClientSecret string, logger *slog.Logger) *Manager {
	clientID, clientSecret := resolveCredentials(customClientID, customClientSecret)

	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	m := &Manager{
		tokenPath: tokenPath,
		logger:    logger,
		oauthConfig: &oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Scopes:       []string{driveFileScope},
			Endpoint:     google.Endpoint,
		},
		fetchEmailFn: fetchDriveUserEmail,
		listenFn:     net.Listen,
	}

	// Try loading existing token.
	if tok, email, err := loadToken(tokenPath); err == nil {
		m.token = tok
		m.accountEmail = email
		m.logger.Info("loaded existing OAuth token", "email", email)
	}

	return m
}

// UpdateCredentials updates OAuth client credentials when configuration changes.
func (m *Manager) UpdateCredentials(customClientID, customClientSecret string) {
	clientID, clientSecret := resolveCredentials(customClientID, customClientSecret)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.oauthConfig.ClientID = clientID
	m.oauthConfig.ClientSecret = clientSecret
}

// CredentialsConfigured reports whether the active OAuth client is a real one
// (embedded at build time or set in config.json) instead of the placeholder.
func (m *Manager) CredentialsConfigured() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return !isPlaceholder(m.oauthConfig.ClientID) && !isPlaceholder(m.oauthConfig.ClientSecret)
}

// SetOnLoginSuccess registers a callback invoked once whenever an OAuth login succeeds.
func (m *Manager) SetOnLoginSuccess(fn func()) {
	m.mu.Lock()
	m.onLoginSuccess = fn
	m.mu.Unlock()
}

// tokenFile is the on-disk format for token.json including email metadata.
type tokenFile struct {
	oauth2.Token
	AccountEmail string `json:"account_email,omitempty"`
}

func loadToken(path string) (*oauth2.Token, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	var tf tokenFile
	if err := json.Unmarshal(data, &tf); err != nil {
		return nil, "", fmt.Errorf("parse token file: %w", err)
	}
	if tf.AccessToken == "" && tf.RefreshToken == "" {
		return nil, "", errors.New("token file contains empty credentials")
	}
	return &tf.Token, tf.AccountEmail, nil
}

func saveToken(path string, tok *oauth2.Token, email string) error {
	tf := tokenFile{Token: *tok, AccountEmail: email}
	data, err := json.MarshalIndent(tf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal token: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("ensure token directory: %w", err)
	}

	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open temp token: %w", err)
	}
	writeErr := func() error {
		if _, err := f.Write(data); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		return f.Close()
	}()
	if writeErr != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp token: %w", writeErr)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename token: %w", err)
	}
	return nil
}

// IsLoggedIn returns true if a token exists in memory.
func (m *Manager) IsLoggedIn() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.token != nil
}

// AccountEmail returns the authenticated user's email, or "" if not logged in.
func (m *Manager) AccountEmail() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.accountEmail
}

// persistingTokenSource wraps an oauth2.TokenSource and persists refreshed tokens to token.json.
type persistingTokenSource struct {
	mgr  *Manager
	base oauth2.TokenSource
	last string
}

func (p *persistingTokenSource) Token() (*oauth2.Token, error) {
	tok, err := p.base.Token()
	if err != nil {
		return nil, err
	}
	if tok.AccessToken != p.last {
		p.last = tok.AccessToken
		p.mgr.mu.Lock()
		p.mgr.token = tok
		email := p.mgr.accountEmail
		tokenPath := p.mgr.tokenPath
		p.mgr.mu.Unlock()
		if saveErr := saveToken(tokenPath, tok, email); saveErr != nil {
			p.mgr.logger.Warn("failed to persist refreshed token", "error", saveErr)
		}
	}
	return tok, nil
}

// TokenSource returns a reusable, auto-refreshing oauth2.TokenSource.
// Refreshed tokens are persisted atomically to token.json.
func (m *Manager) TokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	m.mu.RLock()
	tok := m.token
	var cfgCopy oauth2.Config
	if m.oauthConfig != nil {
		cfgCopy = *m.oauthConfig
	}
	m.mu.RUnlock()

	if tok == nil {
		return nil, errors.New("not logged in")
	}

	base := cfgCopy.TokenSource(ctx, tok)
	return &persistingTokenSource{
		mgr:  m,
		base: base,
		last: tok.AccessToken,
	}, nil
}

// NewDriveService creates an authenticated Drive v3 service.
func (m *Manager) NewDriveService(ctx context.Context) (*drive.Service, error) {
	ts, err := m.TokenSource(ctx)
	if err != nil {
		return nil, err
	}
	srv, err := drive.NewService(ctx, option.WithTokenSource(ts))
	if err != nil {
		return nil, fmt.Errorf("create drive service: %w", err)
	}
	return srv, nil
}

// HandleInvalidGrant removes the stored token and clears session state.
// Called when API returns 401 or invalid_grant.
func (m *Manager) HandleInvalidGrant() {
	m.mu.Lock()
	m.token = nil
	m.accountEmail = ""
	m.mu.Unlock()

	if err := os.Remove(m.tokenPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.logger.Error("failed to remove expired token.json", "error", err)
	}
	m.logger.Warn("token invalidated, user must re-authenticate")
}

// EnqueuePendingFile stores a file path to retry after login completes (onboarding flow).
func (m *Manager) EnqueuePendingFile(path string) {
	m.pendingMu.Lock()
	m.pendingFiles = append(m.pendingFiles, path)
	m.pendingMu.Unlock()
}

// DrainPendingFiles returns and clears all files queued during onboarding.
func (m *Manager) DrainPendingFiles() []string {
	m.pendingMu.Lock()
	defer m.pendingMu.Unlock()
	files := m.pendingFiles
	m.pendingFiles = nil
	return files
}

// TriggerLoginAsync starts the OAuth login flow in a background goroutine if one is
// not already running, ensuring concurrent file events only open a single browser tab.
func (m *Manager) TriggerLoginAsync(openBrowser func(url string) error) {
	m.loginMu.Lock()
	if m.loginInProgress {
		m.loginMu.Unlock()
		return
	}
	m.loginInProgress = true
	m.loginMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := m.StartLoginFlow(ctx, openBrowser); err != nil {
			m.logger.Error("OAuth login flow failed", "error", err)
		}
	}()
}

// StartLoginFlow launches a loopback HTTP server on a free port, opens the browser
// for OAuth consent, and blocks until the callback is received or ctx is cancelled.
func (m *Manager) StartLoginFlow(ctx context.Context, openBrowser func(url string) error) error {
	defer func() {
		m.loginMu.Lock()
		m.loginInProgress = false
		m.loginMu.Unlock()
	}()

	// Fail before touching the browser: a placeholder client_id only produces
	// Google's "Error 401: invalid_client" page, which looks like a crash to users.
	if !m.CredentialsConfigured() {
		m.logger.Error("OAuth credentials missing", "error", ErrMissingCredentials)
		return ErrMissingCredentials
	}

	// Bind to a free port on 127.0.0.1.
	listen := m.listenFn
	if listen == nil {
		listen = net.Listen
	}
	listener, err := listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen loopback: %w", err)
	}
	port := 0
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		port = tcpAddr.Port
	}
	redirectURL := fmt.Sprintf("http://127.0.0.1:%d/callback", port)

	state, err := randomState()
	if err != nil {
		_ = listener.Close()
		return fmt.Errorf("generate oauth state: %w", err)
	}

	m.mu.RLock()
	cfg := *m.oauthConfig
	m.mu.RUnlock()
	cfg.RedirectURL = redirectURL

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != state {
			writeCallbackPage(w, http.StatusBadRequest,
				"Enlace no válido",
				"El enlace de autorización no coincide con esta sesión. Volvé a Go2Drive e intentá vincular la cuenta de nuevo.",
				false)
			select {
			case errCh <- errors.New("oauth callback error: state mismatch"):
			default:
			}
			return
		}
		code := r.URL.Query().Get("code")
		if code == "" {
			errMsg := r.URL.Query().Get("error")
			if errMsg == "" {
				errMsg = "no authorization code received"
			}
			writeCallbackPage(w, http.StatusBadRequest,
				"No se pudo vincular la cuenta",
				"Google rechazó la autorización o cancelaste el proceso. Podés cerrar esta pestaña y volver a intentarlo desde Go2Drive.",
				false)
			select {
			case errCh <- fmt.Errorf("oauth callback error: %s", errMsg):
			default:
			}
			return
		}
		writeCallbackPage(w, http.StatusOK,
			"Go2Drive vinculado correctamente",
			"Tu cuenta de Google ya está conectada. Podés cerrar esta pestaña y volver a tus documentos.",
			true)
		select {
		case codeCh <- code:
		default:
		}
	})

	server := &http.Server{Handler: mux}

	go func() {
		if srvErr := server.Serve(listener); srvErr != nil && !errors.Is(srvErr, http.ErrServerClosed) {
			select {
			case errCh <- fmt.Errorf("oauth callback server: %w", srvErr):
			default:
			}
		}
	}()

	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutCtx)
	}()

	// Generate authorization URL exclusively via oauth2.Config.AuthCodeURL with AccessTypeOffline.
	authURL := cfg.AuthCodeURL(state, oauth2.AccessTypeOffline)
	m.logger.Info("opening browser for OAuth login",
		"auth_url", sanitizeAuthURL(authURL, cfg.ClientSecret),
		"redirect_url", redirectURL,
	)
	if err := openBrowser(authURL); err != nil {
		return fmt.Errorf("open browser for OAuth: %w", err)
	}

	// Wait for code or cancellation.
	var code string
	select {
	case code = <-codeCh:
	case e := <-errCh:
		return e
	case <-ctx.Done():
		return ctx.Err()
	}

	// Exchange authorization code for token.
	tok, err := cfg.Exchange(ctx, code)
	if err != nil {
		return fmt.Errorf("oauth code exchange: %w", err)
	}

	// Fetch the user's email using Drive About.Get (works with drive.file scope).
	email, err := m.fetchEmailFn(ctx, &cfg, tok)
	if err != nil {
		m.logger.Warn("failed to fetch user email, proceeding without it", "error", err)
	}

	// Store token atomically.
	if err := saveToken(m.tokenPath, tok, email); err != nil {
		return fmt.Errorf("save token: %w", err)
	}

	m.mu.Lock()
	m.token = tok
	m.accountEmail = email
	cb := m.onLoginSuccess
	m.mu.Unlock()

	m.logger.Info("OAuth login completed", "email", email)
	if cb != nil {
		cb()
	}
	return nil
}

// writeCallbackPage renders the loopback OAuth result with the same visual
// language as the desktop settings window.
func writeCallbackPage(w http.ResponseWriter, status int, title, message string, success bool) {
	badgeClass := "badge--error"
	badgeIcon := "!"
	if success {
		badgeClass = "badge--ok"
		badgeIcon = "✓"
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	page := `<!doctype html>
<html lang="es">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<link rel="icon" type="image/svg+xml" href="{{FAVICON}}">
<title>{{TITLE}} · Go2Drive</title>
<style>
  :root {
    color-scheme: light dark;
    --bg: #eef2f8; --card: #ffffff; --text: #0f172a; --muted: #64748b;
    --border: #dbe3ef; --accent: #2563eb; --ok: #16a34a; --ok-soft: #dcfce7;
    --bad: #dc2626; --bad-soft: #fee2e2;
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --bg: #0b1220; --card: #131c2e; --text: #e6ebf5; --muted: #94a3b8;
      --border: #27334d; --accent: #60a5fa; --ok: #4ade80;
      --ok-soft: rgba(74,222,128,.14); --bad: #f87171; --bad-soft: rgba(248,113,113,.14);
    }
  }
  * { box-sizing: border-box; }
  body {
    margin: 0; min-height: 100vh; display: grid; place-items: center; padding: 24px;
    background: radial-gradient(circle at 50% 0%, rgba(37, 99, 235, .16), transparent 60%), var(--bg);
    color: var(--text); font-family: "Segoe UI Variable Text", "Segoe UI", system-ui, -apple-system, sans-serif;
  }
  .card {
    width: min(440px, 100%); padding: 38px 34px 28px; text-align: center;
    background: var(--card); border: 1px solid var(--border); border-radius: 22px;
    box-shadow: 0 24px 60px rgba(15, 23, 42, .16);
    animation: rise .28s ease both;
  }
  @keyframes rise { from { opacity: 0; transform: translateY(8px); } to { opacity: 1; transform: none; } }
  .logo { width: 88px; height: 88px; margin: 0 auto 8px; }
  .logo svg { display: block; width: 100%; height: 100%; }
  .badge {
    width: 54px; height: 54px; margin: 0 auto 16px; border-radius: 50%;
    display: grid; place-items: center; font-size: 26px; font-weight: 700;
  }
  .badge--ok { color: var(--ok); background: var(--ok-soft); }
  .badge--error { color: var(--bad); background: var(--bad-soft); }
  h1 { margin: 0 0 10px; font-size: 21px; letter-spacing: -.02em; }
  p { margin: 0; color: var(--muted); font-size: 14px; line-height: 1.6; }
  button {
    margin-top: 24px; width: 100%; padding: 11px 18px; border: 0; border-radius: 12px;
    font: inherit; font-weight: 600; cursor: pointer; color: #fff; background: var(--accent);
    transition: filter .15s ease, transform .05s ease;
  }
  button:hover { filter: brightness(1.06); }
  button:active { transform: translateY(1px); }
  button:disabled { cursor: default; opacity: .7; filter: none; }
  [hidden] { display: none !important; }
  .hint { margin-top: 18px; font-size: 13px; color: var(--muted); line-height: 1.6; }
  kbd {
    display: inline-block; padding: 1px 6px; border-radius: 6px; border: 1px solid var(--border);
    background: var(--bg); font-family: inherit; font-size: 12px; font-weight: 600; color: var(--text);
  }
  .footer { margin-top: 20px; font-size: 11.5px; letter-spacing: .08em; text-transform: uppercase; color: var(--muted); }
</style>
</head>
<body>
  <main class="card">
    <div class="logo" aria-hidden="true">{{LOGO}}</div>
    <div class="badge {{BADGE_CLASS}}" aria-hidden="true">{{BADGE_ICON}}</div>
    <h1>{{TITLE}}</h1>
    <p>{{MESSAGE}}</p>
    <button type="button" id="close-tab">Cerrar esta pestaña</button>
    <p class="hint" id="close-hint" hidden>El navegador no permite cerrar la pestaña por sí solo. Cerrala con <kbd>Ctrl</kbd>+<kbd>W</kbd> o con la X de la pestaña.</p>
    <div class="footer">Go2Drive</div>
  </main>
  <script>
    (function () {
      var button = document.getElementById('close-tab');
      var hint = document.getElementById('close-hint');
      if (!button) { return; }
      button.addEventListener('click', function () {
        button.disabled = true;
        button.textContent = 'Cerrando…';
        // window.close() only closes tabs opened by script; opening '_self' first
        // keeps it working on browsers that allow closing history-less tabs.
        try { window.open('', '_self'); } catch (err) { /* ignored */ }
        window.close();
        // If the tab is still alive after the attempt, the browser blocked it.
        setTimeout(function () {
          button.hidden = true;
          if (hint) { hint.hidden = false; }
        }, 400);
      });
    })();
  </script>
</body>
</html>`

	page = strings.NewReplacer(
		"{{TITLE}}", html.EscapeString(title),
		"{{MESSAGE}}", html.EscapeString(message),
		"{{BADGE_CLASS}}", badgeClass,
		"{{BADGE_ICON}}", badgeIcon,
		"{{LOGO}}", logoMarkup,
		"{{FAVICON}}", logoFavicon,
	).Replace(page)
	_, _ = fmt.Fprint(w, page)
}

func sanitizeAuthURL(rawURL, clientSecret string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		if clientSecret != "" {
			return strings.ReplaceAll(rawURL, clientSecret, "[REDACTED]")
		}
		return rawURL
	}
	q := u.Query()
	if q.Has("client_secret") {
		q.Set("client_secret", "[REDACTED]")
		u.RawQuery = q.Encode()
	}
	sanitized := u.String()
	if clientSecret != "" {
		sanitized = strings.ReplaceAll(sanitized, clientSecret, "[REDACTED]")
	}
	return sanitized
}

func randomState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// fetchDriveUserEmail retrieves the authenticated user's email address via Drive API about.get,
// which requires only the https://www.googleapis.com/auth/drive.file scope.
func fetchDriveUserEmail(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token) (string, error) {
	srv, err := drive.NewService(ctx, option.WithTokenSource(cfg.TokenSource(ctx, tok)))
	if err != nil {
		return "", fmt.Errorf("create drive service for about.get: %w", err)
	}
	about, err := srv.About.Get().Fields("user(emailAddress)").Context(ctx).Do()
	if err != nil {
		return "", fmt.Errorf("drive about.get: %w", err)
	}
	if about.User == nil || about.User.EmailAddress == "" {
		return "", errors.New("drive about.get returned empty user email")
	}
	return about.User.EmailAddress, nil
}

// Logout revokes the token (best-effort) and removes token.json.
func (m *Manager) Logout(ctx context.Context) error {
	m.mu.Lock()
	tok := m.token
	m.token = nil
	m.accountEmail = ""
	m.mu.Unlock()

	// Best-effort token revocation.
	if tok != nil && tok.AccessToken != "" {
		revokeURL := "https://oauth2.googleapis.com/revoke?token=" + tok.AccessToken
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, revokeURL, nil)
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				m.logger.Warn("token revocation request failed", "error", err)
			} else {
				_ = resp.Body.Close()
			}
		}
	}

	if err := os.Remove(m.tokenPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove token.json: %w", err)
	}
	m.logger.Info("user logged out successfully")
	return nil
}
