package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const zohoScopes = "ZohoMail.accounts.READ,ZohoMail.folders.READ,ZohoMail.messages.ALL"

// ZohoLoginOptions configures `cyeam mail login zoho`.
type ZohoLoginOptions struct {
	Name         string
	Region       string // com, com.cn, eu, in, com.au, jp
	ClientID     string
	ClientSecret string
	Port         int
}

func zohoEndpoints(region string) (authBase, apiBase string) {
	r := strings.TrimSpace(strings.TrimPrefix(region, "."))
	if r == "" {
		r = "com"
	}
	return "https://accounts.zoho." + r, "https://mail.zoho." + r + "/api"
}

// DefaultZohoClientID can be set at build time via -ldflags to enable zero-flag `cyeam mail login zoho`.
var DefaultZohoClientID = ""

// LoginZoho runs the browser OAuth2 flow for Zoho Mail and stores the refreshable token.
func LoginZoho(ctx context.Context, opts ZohoLoginOptions, stdout, stderr io.Writer) (OAuthToken, error) {
	if opts.Name == "" {
		opts.Name = "zoho"
	}
	if opts.Region == "" {
		opts.Region = os.Getenv("CYEAM_ZOHO_REGION")
		if opts.Region == "" {
			opts.Region = "com"
		}
	}
	if opts.ClientID == "" {
		opts.ClientID = os.Getenv("CYEAM_ZOHO_CLIENT_ID")
	}
	if opts.ClientID == "" {
		opts.ClientID = DefaultZohoClientID
	}
	if opts.ClientSecret == "" {
		opts.ClientSecret = os.Getenv("CYEAM_ZOHO_CLIENT_SECRET")
	}
	if opts.ClientID == "" {
		return OAuthToken{}, fmt.Errorf("Zoho OAuth requires --client-id or CYEAM_ZOHO_CLIENT_ID")
	}
	if opts.Port == 0 {
		opts.Port = 8765
	}
	authBase, apiBase := zohoEndpoints(opts.Region)
	tokenURL := authBase + "/oauth/v2/token"

	res, err := runBrowserOAuth(ctx, browserOAuthConfig{
		Provider:     "zoho",
		AuthURL:      authBase + "/oauth/v2/auth",
		TokenURL:     tokenURL,
		ClientID:     opts.ClientID,
		ClientSecret: opts.ClientSecret,
		Scopes:       zohoScopes,
		ExtraParams: map[string]string{
			"access_type": "offline",
			"prompt":      "consent",
		},
		Port:    opts.Port,
		UsePKCE: false,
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
		Provider:     "zoho",
		Region:       opts.Region,
		ClientID:     opts.ClientID,
		ClientSecret: opts.ClientSecret,
		TokenURL:     tokenURL,
		AccessToken:  res.AccessToken,
		RefreshToken: res.RefreshToken,
		Expiry:       time.Now().Add(time.Duration(expiresIn) * time.Second).Unix(),
	}
	if accountID, email, err := fetchZohoPrimaryAccount(ctx, apiBase, res.AccessToken); err == nil {
		tok.AccountID = accountID
		tok.Email = email
	}
	if err := StoreOAuthToken(tok); err != nil {
		return OAuthToken{}, err
	}
	return tok, nil
}

func fetchZohoPrimaryAccount(ctx context.Context, apiBase, accessToken string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/accounts", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Zoho-oauthtoken "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", "", fmt.Errorf("zoho accounts HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var res struct {
		Data []struct {
			AccountID           string `json:"accountId"`
			PrimaryEmailAddress string `json:"primaryEmailAddress"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", "", err
	}
	if len(res.Data) == 0 {
		return "", "", fmt.Errorf("no Zoho Mail accounts found")
	}
	return res.Data[0].AccountID, res.Data[0].PrimaryEmailAddress, nil
}

// ZohoProvider accesses Zoho Mail via Zoho Mail REST API with automatic OAuth2 token refresh.
type ZohoProvider struct {
	name       string
	apiBase    string
	tokenFetch func(context.Context) (OAuthToken, error)
	httpClient *http.Client
}

func NewZohoProvider(name string) *ZohoProvider {
	if name == "" {
		name = "zoho"
	}
	client := &http.Client{Timeout: 30 * time.Second}
	return &ZohoProvider{
		name: name,
		tokenFetch: func(ctx context.Context) (OAuthToken, error) {
			return RefreshOAuthTokenIfNeeded(ctx, name, client)
		},
		httpClient: client,
	}
}

func (p *ZohoProvider) Name() string { return p.name }

func (p *ZohoProvider) resolveTokenAndBase(ctx context.Context) (OAuthToken, string, error) {
	tok, err := p.tokenFetch(ctx)
	if err != nil {
		return OAuthToken{}, "", err
	}
	apiBase := p.apiBase
	if apiBase == "" {
		_, apiBase = zohoEndpoints(tok.Region)
	}
	if tok.AccountID == "" {
		accountID, email, err := fetchZohoPrimaryAccount(ctx, apiBase, tok.AccessToken)
		if err != nil {
			return OAuthToken{}, "", err
		}
		tok.AccountID = accountID
		if tok.Email == "" {
			tok.Email = email
		}
		_ = StoreOAuthToken(tok)
	}
	return tok, apiBase, nil
}

func (p *ZohoProvider) doJSON(ctx context.Context, method, path string, body any, out any) error {
	tok, apiBase, err := p.resolveTokenAndBase(ctx)
	if err != nil {
		return err
	}
	fullPath := strings.ReplaceAll(path, "{accountId}", url.PathEscape(tok.AccountID))
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, apiBase+fullPath, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Zoho-oauthtoken "+tok.AccessToken)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("Zoho 授权失效或权限不足，请运行 `cyeam mail login zoho` 重新授权 (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Zoho Mail API HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decode Zoho response: %w", err)
		}
	}
	return nil
}

func (p *ZohoProvider) inboxFolderID(ctx context.Context) (string, error) {
	var resp struct {
		Data []struct {
			FolderID   string `json:"folderId"`
			FolderName string `json:"folderName"`
			FolderType string `json:"folderType"`
		} `json:"data"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/accounts/{accountId}/folders", nil, &resp); err != nil {
		return "", err
	}
	for _, f := range resp.Data {
		if strings.EqualFold(f.FolderType, "Inbox") || strings.EqualFold(f.FolderName, "Inbox") {
			return f.FolderID, nil
		}
	}
	if len(resp.Data) > 0 {
		return resp.Data[0].FolderID, nil
	}
	return "", fmt.Errorf("Zoho INBOX folder not found")
}

func (p *ZohoProvider) ListRecent(ctx context.Context, limit int) ([]Summary, error) {
	if limit <= 0 {
		limit = 20
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	q.Set("sortorder", "false")
	if folderID, err := p.inboxFolderID(ctx); err == nil && folderID != "" {
		q.Set("folderId", folderID)
	}
	var resp struct {
		Data []struct {
			MessageID    string `json:"messageId"`
			FolderID     string `json:"folderId"`
			Sender       string `json:"sender"`
			FromAddress  string `json:"fromAddress"`
			Subject      string `json:"subject"`
			ReceivedTime string `json:"receivedTime"`
			Status       string `json:"status"` // "0" = unread, "1" = read
		} `json:"data"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/accounts/{accountId}/messages/view?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(resp.Data))
	for _, m := range resp.Data {
		from := m.FromAddress
		if m.Sender != "" && m.Sender != m.FromAddress && m.FromAddress != "" {
			from = fmt.Sprintf("%s <%s>", m.Sender, m.FromAddress)
		} else if from == "" {
			from = m.Sender
		}
		var t time.Time
		if ms, err := strconv.ParseInt(m.ReceivedTime, 10, 64); err == nil && ms > 0 {
			t = time.UnixMilli(ms).UTC()
		}
		out = append(out, Summary{
			ID:      m.MessageID,
			From:    from,
			Subject: m.Subject,
			Date:    t,
			Unread:  m.Status == "0",
		})
	}
	return out, nil
}

func (p *ZohoProvider) Read(ctx context.Context, id string, markRead bool) (*Message, error) {
	if markRead {
		if _, err := p.MarkRead(ctx, []string{id}); err != nil {
			return nil, err
		}
	}
	folderID, err := p.inboxFolderID(ctx)
	if err != nil {
		return nil, err
	}
	var metaResp struct {
		Data struct {
			FromAddress  string `json:"fromAddress"`
			ToAddress    string `json:"toAddress"`
			CcAddress    string `json:"ccAddress"`
			Subject      string `json:"subject"`
			ReceivedTime string `json:"receivedTime"`
		} `json:"data"`
	}
	base := fmt.Sprintf("/accounts/{accountId}/folders/%s/messages/%s", url.PathEscape(folderID), url.PathEscape(id))
	_ = p.doJSON(ctx, http.MethodGet, base+"/details", nil, &metaResp)

	var contentResp struct {
		Data struct {
			Content string `json:"content"`
		} `json:"data"`
	}
	if err := p.doJSON(ctx, http.MethodGet, base+"/content", nil, &contentResp); err != nil {
		return nil, err
	}
	var t time.Time
	if ms, err := strconv.ParseInt(metaResp.Data.ReceivedTime, 10, 64); err == nil && ms > 0 {
		t = time.UnixMilli(ms).UTC()
	}
	return &Message{
		From:    metaResp.Data.FromAddress,
		To:      metaResp.Data.ToAddress,
		Cc:      metaResp.Data.CcAddress,
		Subject: metaResp.Data.Subject,
		Date:    t,
		Body:    strings.TrimSpace(stripHTML(contentResp.Data.Content)),
	}, nil
}

func (p *ZohoProvider) updateReadMode(ctx context.Context, ids []string, mode string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	payload := map[string]any{
		"mode":      mode,
		"messageId": ids,
	}
	if err := p.doJSON(ctx, http.MethodPut, "/accounts/{accountId}/updatemessage", payload, nil); err != nil {
		return nil, err
	}
	return ids, nil
}

func (p *ZohoProvider) MarkRead(ctx context.Context, ids []string) ([]string, error) {
	return p.updateReadMode(ctx, ids, "markAsRead")
}

func (p *ZohoProvider) MarkUnread(ctx context.Context, ids []string) ([]string, error) {
	return p.updateReadMode(ctx, ids, "markAsUnread")
}

func (p *ZohoProvider) MarkAllRead(ctx context.Context) ([]string, error) {
	q := url.Values{}
	q.Set("status", "unread")
	q.Set("limit", "200")
	if folderID, err := p.inboxFolderID(ctx); err == nil && folderID != "" {
		q.Set("folderId", folderID)
	}
	var resp struct {
		Data []struct {
			MessageID string `json:"messageId"`
		} `json:"data"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/accounts/{accountId}/messages/view?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(resp.Data))
	for _, m := range resp.Data {
		if m.MessageID != "" {
			ids = append(ids, m.MessageID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return p.MarkRead(ctx, ids)
}

func (p *ZohoProvider) Send(ctx context.Context, to, cc []string, subject, body string) error {
	tok, _, err := p.resolveTokenAndBase(ctx)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"fromAddress": tok.Email,
		"toAddress":   strings.Join(to, ","),
		"subject":     subject,
		"content":     body,
		"mailFormat":  "plaintext",
	}
	if len(cc) > 0 {
		payload["ccAddress"] = strings.Join(cc, ",")
	}
	return p.doJSON(ctx, http.MethodPost, "/accounts/{accountId}/messages", payload, nil)
}
