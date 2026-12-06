package mail

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mnhkahn/cyeam-cli/internal/auth"
	"github.com/zalando/go-keyring"
)

const mailKeychainService = "cyeam-cli"

// OAuthToken stores an OAuth2 mailbox session (kept in OS Keychain or a 0600 file).
type OAuthToken struct {
	Name         string `json:"name"`
	Provider     string `json:"provider"` // "gmail" or "zoho"
	Email        string `json:"email,omitempty"`
	AccountID    string `json:"account_id,omitempty"` // Zoho accountId
	Region       string `json:"region,omitempty"`     // Zoho region (com, com.cn, eu, ...)
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	TokenURL     string `json:"token_url"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	Expiry       int64  `json:"expiry"`
}

func oauthDir() (string, error) {
	dir := os.Getenv("CYEAM_AUTH_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".cyeam")
	}
	sub := filepath.Join(dir, "mail-oauth")
	if err := os.MkdirAll(sub, 0700); err != nil {
		return "", err
	}
	return sub, nil
}

func oauthIndexPath() (string, error) {
	dir, err := oauthDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "accounts.json"), nil
}

func oauthTokenFilePath(name string) (string, error) {
	dir, err := oauthDir()
	if err != nil {
		return "", err
	}
	safe := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(name)
	return filepath.Join(dir, safe+".json"), nil
}

func oauthKeychainAccount(name string) string {
	return "mail_oauth_" + name
}

func loadOAuthIndex() ([]AccountInfo, error) {
	path, err := oauthIndexPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var accounts []AccountInfo
	if err := json.Unmarshal(b, &accounts); err != nil {
		return nil, err
	}
	return accounts, nil
}

func saveOAuthIndex(accounts []AccountInfo) error {
	path, err := oauthIndexPath()
	if err != nil {
		return err
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].Name < accounts[j].Name })
	data, err := json.MarshalIndent(accounts, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func StoreOAuthToken(t OAuthToken) error {
	if t.Name == "" {
		return fmt.Errorf("oauth account name is required")
	}
	data, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("marshal oauth token: %w", err)
	}
	storedInKeychain := false
	if os.Getenv("CYEAM_AUTH_DIR") == "" {
		if err := keyring.Set(mailKeychainService, oauthKeychainAccount(t.Name), string(data)); err == nil {
			storedInKeychain = true
			if p, perr := oauthTokenFilePath(t.Name); perr == nil {
				_ = os.Remove(p)
			}
		}
	}
	if !storedInKeychain {
		p, err := oauthTokenFilePath(t.Name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(p, data, 0600); err != nil {
			return err
		}
	}
	accounts, err := loadOAuthIndex()
	if err != nil {
		return err
	}
	info := AccountInfo{
		Name:     t.Name,
		Provider: t.Provider,
		Email:    t.Email,
		Region:   t.Region,
	}
	replaced := false
	for i := range accounts {
		if accounts[i].Name == t.Name {
			accounts[i] = info
			replaced = true
			break
		}
	}
	if !replaced {
		accounts = append(accounts, info)
	}
	return saveOAuthIndex(accounts)
}

func LoadOAuthToken(name string) (OAuthToken, error) {
	if os.Getenv("CYEAM_AUTH_DIR") == "" {
		if s, err := keyring.Get(mailKeychainService, oauthKeychainAccount(name)); err == nil {
			var t OAuthToken
			if err := json.Unmarshal([]byte(s), &t); err != nil {
				return OAuthToken{}, fmt.Errorf("unmarshal oauth token: %w", err)
			}
			return t, nil
		}
	}
	p, err := oauthTokenFilePath(name)
	if err != nil {
		return OAuthToken{}, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return OAuthToken{}, fmt.Errorf("mail oauth account %q not logged in", name)
		}
		return OAuthToken{}, err
	}
	var t OAuthToken
	if err := json.Unmarshal(b, &t); err != nil {
		return OAuthToken{}, fmt.Errorf("unmarshal oauth token: %w", err)
	}
	return t, nil
}

func DeleteOAuthToken(name string) error {
	if os.Getenv("CYEAM_AUTH_DIR") == "" {
		_ = keyring.Delete(mailKeychainService, oauthKeychainAccount(name))
	}
	if p, err := oauthTokenFilePath(name); err == nil {
		_ = os.Remove(p)
	}
	accounts, err := loadOAuthIndex()
	if err != nil {
		return err
	}
	kept := accounts[:0]
	for _, a := range accounts {
		if a.Name != name {
			kept = append(kept, a)
		}
	}
	return saveOAuthIndex(kept)
}

// RefreshOAuthTokenIfNeeded returns a valid access token, transparently refreshing and
// persisting rotated refresh tokens whenever the current access token is within 60s of expiry.
func RefreshOAuthTokenIfNeeded(ctx context.Context, name string, httpClient *http.Client) (OAuthToken, error) {
	tok, err := LoadOAuthToken(name)
	if err != nil {
		return OAuthToken{}, err
	}
	if time.Now().Unix() < tok.Expiry-60 && tok.AccessToken != "" {
		return tok, nil
	}
	if tok.RefreshToken == "" {
		return OAuthToken{}, fmt.Errorf("account %q has no refresh token, run `cyeam mail login %s` again", name, tok.Provider)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", tok.ClientID)
	if tok.ClientSecret != "" {
		form.Set("client_secret", tok.ClientSecret)
	}
	form.Set("refresh_token", tok.RefreshToken)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tok.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return OAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := httpClient.Do(req)
	if err != nil {
		return OAuthToken{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return OAuthToken{}, fmt.Errorf("refresh %s token failed (HTTP %d), run `cyeam mail login %s`: %s",
			tok.Provider, resp.StatusCode, tok.Provider, strings.TrimSpace(string(body)))
	}
	var refreshed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &refreshed); err != nil {
		return OAuthToken{}, fmt.Errorf("decode refresh response: %w", err)
	}
	if refreshed.AccessToken == "" {
		return OAuthToken{}, fmt.Errorf("empty access_token in refresh response for %q", name)
	}
	tok.AccessToken = refreshed.AccessToken
	if refreshed.RefreshToken != "" {
		tok.RefreshToken = refreshed.RefreshToken
	}
	expiresIn := refreshed.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	tok.Expiry = time.Now().Add(time.Duration(expiresIn) * time.Second).Unix()
	if err := StoreOAuthToken(tok); err != nil {
		return OAuthToken{}, fmt.Errorf("store refreshed token: %w", err)
	}
	return tok, nil
}

type browserOAuthConfig struct {
	Provider     string
	AuthURL      string
	TokenURL     string
	ClientID     string
	ClientSecret string
	Scopes       string
	ExtraParams  map[string]string
	Port         int
	UsePKCE      bool
}

type oauthTokenResult struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func randomURLSafe(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// runBrowserOAuth starts a local loopback callback listener, opens the provider's
// consent page in the user's browser, waits for the authorization code, and exchanges
// it for access + refresh tokens.
func runBrowserOAuth(ctx context.Context, cfg browserOAuthConfig, stdout, stderr io.Writer) (oauthTokenResult, error) {
	if cfg.ClientID == "" {
		return oauthTokenResult{}, fmt.Errorf("%s OAuth client_id is required", cfg.Provider)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return oauthTokenResult{}, fmt.Errorf("listen %s for OAuth callback: %w", addr, err)
	}
	defer ln.Close()

	actualPort := ln.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", actualPort)

	state, err := randomURLSafe(24)
	if err != nil {
		return oauthTokenResult{}, err
	}
	var verifier string
	if cfg.UsePKCE {
		verifier, err = randomURLSafe(48)
		if err != nil {
			return oauthTokenResult{}, err
		}
	}

	params := url.Values{}
	params.Set("client_id", cfg.ClientID)
	params.Set("redirect_uri", redirectURI)
	params.Set("response_type", "code")
	params.Set("scope", cfg.Scopes)
	params.Set("state", state)
	if cfg.UsePKCE {
		params.Set("code_challenge", pkceChallenge(verifier))
		params.Set("code_challenge_method", "S256")
	}
	for k, v := range cfg.ExtraParams {
		params.Set(k, v)
	}
	authorizeURL := cfg.AuthURL + "?" + params.Encode()

	type cbResult struct {
		code string
		err  error
	}
	codeCh := make(chan cbResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if errMsg := q.Get("error"); errMsg != "" {
			desc := q.Get("error_description")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, "<h3>授权失败：%s</h3><p>%s</p>", errMsg, desc)
			select {
			case codeCh <- cbResult{err: fmt.Errorf("authorization denied: %s %s", errMsg, desc)}:
			default:
			}
			return
		}
		if q.Get("state") != state {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, "Invalid state parameter")
			select {
			case codeCh <- cbResult{err: errors.New("OAuth state mismatch")}:
			default:
			}
			return
		}
		code := q.Get("code")
		if code == "" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, "Missing authorization code")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<h3>授权成功</h3><p>可以关闭此页面并返回终端。</p>")
		select {
		case codeCh <- cbResult{code: code}:
		default:
		}
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	fmt.Fprintf(stderr, "Open this URL to authorize %s:\n%s\n", cfg.Provider, authorizeURL)
	_ = auth.OpenBrowser(authorizeURL)
	fmt.Fprintf(stderr, "Waiting for %s OAuth callback on %s ...\n", cfg.Provider, redirectURI)

	var code string
	select {
	case res := <-codeCh:
		if res.err != nil {
			return oauthTokenResult{}, res.err
		}
		code = res.code
	case <-ctx.Done():
		return oauthTokenResult{}, ctx.Err()
	case <-time.After(5 * time.Minute):
		return oauthTokenResult{}, errors.New("timed out waiting for OAuth callback")
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	form.Set("redirect_uri", redirectURI)
	if cfg.UsePKCE {
		form.Set("code_verifier", verifier)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthTokenResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return oauthTokenResult{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return oauthTokenResult{}, fmt.Errorf("exchange %s code failed (HTTP %d): %s",
			cfg.Provider, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out oauthTokenResult
	if err := json.Unmarshal(body, &out); err != nil {
		return oauthTokenResult{}, fmt.Errorf("decode token response: %w", err)
	}
	if out.AccessToken == "" {
		return oauthTokenResult{}, fmt.Errorf("%s token response missing access_token", cfg.Provider)
	}
	return out, nil
}

func outlookConnected() bool {
	_, err := auth.LoadToken()
	return err == nil
}

// ListAllAccounts returns all OAuth-connected accounts (including Outlook via `cyeam login`)
// and all IMAP accounts configured in ~/.cyeam/mail.json.
func ListAllAccounts() ([]AccountInfo, error) {
	var accounts []AccountInfo
	seen := make(map[string]bool)

	if outlookConnected() {
		accounts = append(accounts, AccountInfo{
			Name:     "outlook",
			Provider: "outlook",
		})
		seen["outlook"] = true
	}

	if oauthAccounts, err := loadOAuthIndex(); err == nil {
		for _, a := range oauthAccounts {
			if !seen[a.Name] {
				accounts = append(accounts, a)
				seen[a.Name] = true
			}
		}
	}

	if cfg, err := LoadConfig(); err == nil {
		for _, a := range cfg.Accounts {
			if !seen[a.Name] {
				email, _ := a.GetUsername()
				accounts = append(accounts, AccountInfo{
					Name:     a.Name,
					Provider: "imap",
					Email:    email,
				})
				seen[a.Name] = true
			}
		}
	}
	return accounts, nil
}

// ResolveProvider returns a Provider for the named account, checking Outlook, OAuth accounts
// (Gmail / Zoho), and ~/.cyeam/mail.json IMAP accounts in order.
func ResolveProvider(name string) (Provider, error) {
	if tok, err := LoadOAuthToken(name); err == nil {
		switch tok.Provider {
		case "outlook":
			return NewOutlookOAuthProvider(tok.Name), nil
		case "gmail":
			return NewGmailProvider(tok.Name), nil
		case "zoho":
			return NewZohoProvider(tok.Name), nil
		default:
			return nil, fmt.Errorf("unsupported oauth provider %q for account %q", tok.Provider, name)
		}
	}
	if strings.EqualFold(name, "outlook") || strings.EqualFold(name, "microsoft") {
		if !outlookConnected() {
			return nil, fmt.Errorf("outlook account not logged in; run `cyeam mail login outlook` or `cyeam login`")
		}
		return NewOutlookProvider("outlook"), nil
	}
	if cfg, err := LoadConfig(); err == nil {
		if acc, err := cfg.FindAccount(name); err == nil {
			return NewIMAPProvider(acc), nil
		}
	}
	return nil, fmt.Errorf("mail account %q not found; run `cyeam mail accounts` or `cyeam mail login <outlook|gmail|zoho>`", name)
}

// ResolveAllProviders returns all connected OAuth providers plus all IMAP accounts.
func ResolveAllProviders() ([]Provider, error) {
	var providers []Provider
	seen := make(map[string]bool)

	if outlookConnected() {
		providers = append(providers, NewOutlookProvider("outlook"))
		seen["outlook"] = true
	}

	if oauthAccounts, err := loadOAuthIndex(); err == nil {
		for _, a := range oauthAccounts {
			if seen[a.Name] {
				continue
			}
			switch a.Provider {
			case "outlook":
				providers = append(providers, NewOutlookOAuthProvider(a.Name))
				seen[a.Name] = true
			case "gmail":
				providers = append(providers, NewGmailProvider(a.Name))
				seen[a.Name] = true
			case "zoho":
				providers = append(providers, NewZohoProvider(a.Name))
				seen[a.Name] = true
			}
		}
	}

	if cfg, err := LoadConfig(); err == nil {
		for _, a := range cfg.Accounts {
			if !seen[a.Name] {
				providers = append(providers, NewIMAPProvider(a))
				seen[a.Name] = true
			}
		}
	}

	if len(providers) == 0 {
		return nil, fmt.Errorf("no mail accounts configured; run `cyeam mail login <outlook|gmail|zoho>` or create ~/.cyeam/mail.json")
	}
	return providers, nil
}
