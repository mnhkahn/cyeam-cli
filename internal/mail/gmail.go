package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	gmailAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	gmailTokenURL = "https://oauth2.googleapis.com/token"
	gmailAPIBase  = "https://gmail.googleapis.com/gmail/v1"
	gmailScopes   = "https://www.googleapis.com/auth/gmail.modify"
)

// GmailLoginOptions configures `cyeam mail login gmail`.
type GmailLoginOptions struct {
	Name         string
	ClientID     string
	ClientSecret string
	Port         int
}

// DefaultGmailClientID can be set at build time via -ldflags to enable zero-flag `cyeam mail login gmail`.
var DefaultGmailClientID = ""

// LoginGmail runs the browser OAuth2 PKCE flow for Gmail and stores the refreshable token.
func LoginGmail(ctx context.Context, opts GmailLoginOptions, stdout, stderr io.Writer) (OAuthToken, error) {
	if opts.Name == "" {
		opts.Name = "gmail"
	}
	if opts.ClientID == "" {
		opts.ClientID = os.Getenv("CYEAM_GMAIL_CLIENT_ID")
	}
	if opts.ClientID == "" {
		opts.ClientID = DefaultGmailClientID
	}
	if opts.ClientSecret == "" {
		opts.ClientSecret = os.Getenv("CYEAM_GMAIL_CLIENT_SECRET")
	}
	if opts.ClientID == "" {
		return OAuthToken{}, fmt.Errorf("Gmail OAuth requires --client-id or CYEAM_GMAIL_CLIENT_ID")
	}
	res, err := runBrowserOAuth(ctx, browserOAuthConfig{
		Provider:     "gmail",
		AuthURL:      gmailAuthURL,
		TokenURL:     gmailTokenURL,
		ClientID:     opts.ClientID,
		ClientSecret: opts.ClientSecret,
		Scopes:       gmailScopes,
		ExtraParams: map[string]string{
			"access_type": "offline",
			"prompt":      "consent",
		},
		Port:    opts.Port,
		UsePKCE: true,
	}, stdout, stderr)
	if err != nil {
		return OAuthToken{}, err
	}
	expiresIn := res.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	tok := OAuthToken{
		Name:         opts.Name,
		Provider:     "gmail",
		ClientID:     opts.ClientID,
		ClientSecret: opts.ClientSecret,
		TokenURL:     gmailTokenURL,
		AccessToken:  res.AccessToken,
		RefreshToken: res.RefreshToken,
		Expiry:       time.Now().Add(time.Duration(expiresIn) * time.Second).Unix(),
	}
	// Best-effort profile lookup to record the email address.
	if email, err := fetchGmailEmail(ctx, gmailAPIBase, res.AccessToken); err == nil {
		tok.Email = email
	}
	if err := StoreOAuthToken(tok); err != nil {
		return OAuthToken{}, err
	}
	return tok, nil
}

func fetchGmailEmail(ctx context.Context, baseURL, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/users/me/profile", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("profile HTTP %d", resp.StatusCode)
	}
	var p struct {
		EmailAddress string `json:"emailAddress"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return "", err
	}
	return p.EmailAddress, nil
}

// GmailProvider accesses Gmail via the Gmail REST API with automatic OAuth2 token refresh.
type GmailProvider struct {
	name        string
	baseURL     string
	tokenSource func(context.Context) (string, error)
	httpClient  *http.Client
}

func NewGmailProvider(name string) *GmailProvider {
	if name == "" {
		name = "gmail"
	}
	client := &http.Client{Timeout: 30 * time.Second}
	return &GmailProvider{
		name:    name,
		baseURL: gmailAPIBase,
		tokenSource: func(ctx context.Context) (string, error) {
			tok, err := RefreshOAuthTokenIfNeeded(ctx, name, client)
			if err != nil {
				return "", err
			}
			return tok.AccessToken, nil
		},
		httpClient: client,
	}
}

func (p *GmailProvider) Name() string { return p.name }

func (p *GmailProvider) doJSON(ctx context.Context, method, path string, body any, out any) error {
	tok, err := p.tokenSource(ctx)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("Gmail 授权失效或权限不足，请运行 `cyeam mail login gmail` 重新授权 (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Gmail API HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decode Gmail response: %w", err)
		}
	}
	return nil
}

func (p *GmailProvider) ListRecent(ctx context.Context, limit int) ([]Summary, error) {
	if limit <= 0 {
		limit = 20
	}
	q := url.Values{}
	q.Set("labelIds", "INBOX")
	q.Set("maxResults", fmt.Sprintf("%d", limit))

	var listResp struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/users/me/messages?"+q.Encode(), nil, &listResp); err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(listResp.Messages))
	for _, item := range listResp.Messages {
		mq := url.Values{}
		mq.Set("format", "metadata")
		mq.Add("metadataHeaders", "From")
		mq.Add("metadataHeaders", "Subject")
		mq.Add("metadataHeaders", "Date")
		var meta struct {
			ID           string   `json:"id"`
			LabelIDs     []string `json:"labelIds"`
			InternalDate string   `json:"internalDate"`
			Payload      struct {
				Headers []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"headers"`
			} `json:"payload"`
		}
		if err := p.doJSON(ctx, http.MethodGet, "/users/me/messages/"+url.PathEscape(item.ID)+"?"+mq.Encode(), nil, &meta); err != nil {
			return nil, err
		}
		s := Summary{
			ID:     meta.ID,
			Unread: slices.Contains(meta.LabelIDs, "UNREAD"),
		}
		for _, h := range meta.Payload.Headers {
			switch strings.ToLower(h.Name) {
			case "from":
				s.From = h.Value
			case "subject":
				s.Subject = h.Value
			case "date":
				if parsed, err := parseEmailDate(h.Value); err == nil {
					s.Date = parsed
				}
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func (p *GmailProvider) Read(ctx context.Context, id string, markRead bool) (*Message, error) {
	if markRead {
		if _, err := p.MarkRead(ctx, []string{id}); err != nil {
			return nil, err
		}
	}
	var resp struct {
		Raw string `json:"raw"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/users/me/messages/"+url.PathEscape(id)+"?format=raw", nil, &resp); err != nil {
		return nil, err
	}
	rawBytes, err := base64.RawURLEncoding.DecodeString(resp.Raw)
	if err != nil {
		rawBytes, err = base64.URLEncoding.DecodeString(resp.Raw)
		if err != nil {
			return nil, fmt.Errorf("decode Gmail raw message: %w", err)
		}
	}
	return ParseMessage(bytes.NewReader(rawBytes))
}

func (p *GmailProvider) MarkRead(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	payload := map[string]any{
		"ids":            ids,
		"removeLabelIds": []string{"UNREAD"},
	}
	if err := p.doJSON(ctx, http.MethodPost, "/users/me/messages/batchModify", payload, nil); err != nil {
		return nil, err
	}
	return ids, nil
}

func (p *GmailProvider) MarkUnread(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	payload := map[string]any{
		"ids":         ids,
		"addLabelIds": []string{"UNREAD"},
	}
	if err := p.doJSON(ctx, http.MethodPost, "/users/me/messages/batchModify", payload, nil); err != nil {
		return nil, err
	}
	return ids, nil
}

func (p *GmailProvider) MarkAllRead(ctx context.Context) ([]string, error) {
	q := url.Values{}
	q.Add("labelIds", "INBOX")
	q.Add("labelIds", "UNREAD")
	q.Set("maxResults", "500")
	var listResp struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/users/me/messages?"+q.Encode(), nil, &listResp); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(listResp.Messages))
	for _, m := range listResp.Messages {
		ids = append(ids, m.ID)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return p.MarkRead(ctx, ids)
}

func (p *GmailProvider) Send(ctx context.Context, to, cc []string, subject, body string) error {
	var msg strings.Builder
	msg.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	if len(cc) > 0 {
		msg.WriteString("Cc: " + strings.Join(cc, ", ") + "\r\n")
	}
	msg.WriteString("Subject: " + subject + "\r\n")
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	msg.WriteString(body)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(msg.String()))
	return p.doJSON(ctx, http.MethodPost, "/users/me/messages/send", map[string]string{"raw": encoded}, nil)
}

func parseEmailDate(raw string) (time.Time, error) {
	formats := []string{
		time.RFC1123Z,
		time.RFC1123,
		"Mon, 2 Jan 2006 15:04:05 -0700",
		"Mon, 2 Jan 2006 15:04:05 -0700 (MST)",
		"2 Jan 2006 15:04:05 -0700",
		time.RFC3339,
	}
	for _, layout := range formats {
		if t, err := time.Parse(layout, strings.TrimSpace(raw)); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized date %q", raw)
}
