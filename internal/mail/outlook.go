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
	"strings"
	"time"

	"github.com/mnhkahn/cyeam-cli/internal/auth"
)

const (
	outlookGraphBase       = "https://graph.microsoft.com/v1.0"
	outlookAuthURL         = "https://login.microsoftonline.com/common/oauth2/v2.0/authorize"
	outlookTokenURL        = "https://login.microsoftonline.com/common/oauth2/v2.0/token"
	outlookMailScopes      = "Mail.ReadWrite Mail.Send User.Read offline_access openid profile"
	DefaultOutlookClientID = "e1f582c1-1568-4347-8c5b-1906164e637f"
)

// OutlookLoginOptions configures `cyeam mail login outlook`.
type OutlookLoginOptions struct {
	Name     string
	ClientID string
	Port     int
}

// LoginOutlook authorizes an Outlook / Microsoft 365 mailbox.
// By default (no custom --name or --client-id), it uses the built-in client ID and
// shares the primary `cyeam login` Microsoft session. When a custom --client-id or
// account alias is provided, it runs the standard browser OAuth2 PKCE flow and stores
// an independent auto-refreshing token.
func LoginOutlook(ctx context.Context, opts OutlookLoginOptions, stdout, stderr io.Writer) (*OAuthToken, error) {
	if opts.ClientID == "" {
		opts.ClientID = os.Getenv("CYEAM_OUTLOOK_CLIENT_ID")
	}
	if opts.ClientID == "" {
		opts.ClientID = DefaultOutlookClientID
	}
	alias := strings.TrimSpace(opts.Name)
	if (alias == "" || strings.EqualFold(alias, "outlook")) && opts.ClientID == DefaultOutlookClientID && opts.Port == 0 {
		if err := auth.Login(ctx, stdout, stderr); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if alias == "" {
		alias = "outlook"
	}
	res, err := runBrowserOAuth(ctx, browserOAuthConfig{
		Provider: "outlook",
		AuthURL:  outlookAuthURL,
		TokenURL: outlookTokenURL,
		ClientID: opts.ClientID,
		Scopes:   outlookMailScopes,
		Port:     opts.Port,
		UsePKCE:  true,
	}, stdout, stderr)
	if err != nil {
		return nil, err
	}
	expiresIn := res.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	tok := OAuthToken{
		Name:         alias,
		Provider:     "outlook",
		ClientID:     opts.ClientID,
		TokenURL:     outlookTokenURL,
		AccessToken:  res.AccessToken,
		RefreshToken: res.RefreshToken,
		Expiry:       time.Now().Add(time.Duration(expiresIn) * time.Second).Unix(),
	}
	if email, err := fetchOutlookEmail(ctx, outlookGraphBase, res.AccessToken); err == nil {
		tok.Email = email
	}
	if err := StoreOAuthToken(tok); err != nil {
		return nil, err
	}
	return &tok, nil
}

func fetchOutlookEmail(ctx context.Context, baseURL, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/me?$select=mail,userPrincipalName", nil)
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
		return "", fmt.Errorf("graph /me HTTP %d", resp.StatusCode)
	}
	var me struct {
		Mail              string `json:"mail"`
		UserPrincipalName string `json:"userPrincipalName"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		return "", err
	}
	if me.Mail != "" {
		return me.Mail, nil
	}
	return me.UserPrincipalName, nil
}

// OutlookProvider accesses Outlook / Hotmail / Microsoft 365 via Microsoft Graph API,
// either reusing `cyeam login` or using a dedicated OAuth2 token with automatic refresh.
type OutlookProvider struct {
	name        string
	baseURL     string
	tokenSource func(context.Context) (string, error)
	httpClient  *http.Client
}

func NewOutlookProvider(name string) *OutlookProvider {
	if name == "" {
		name = "outlook"
	}
	return &OutlookProvider{
		name:        name,
		baseURL:     outlookGraphBase,
		tokenSource: auth.GetAccessToken,
		httpClient:  &http.Client{Timeout: 30 * time.Second},
	}
}

func NewOutlookOAuthProvider(name string) *OutlookProvider {
	if name == "" {
		name = "outlook"
	}
	client := &http.Client{Timeout: 30 * time.Second}
	return &OutlookProvider{
		name:    name,
		baseURL: outlookGraphBase,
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

func (p *OutlookProvider) Name() string { return p.name }

type graphEmailAddress struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type graphRecipient struct {
	EmailAddress graphEmailAddress `json:"emailAddress"`
}

type graphMessage struct {
	ID               string           `json:"id"`
	Subject          string           `json:"subject"`
	From             *graphRecipient  `json:"from"`
	ToRecipients     []graphRecipient `json:"toRecipients"`
	CcRecipients     []graphRecipient `json:"ccRecipients"`
	ReceivedDateTime string           `json:"receivedDateTime"`
	IsRead           bool             `json:"isRead"`
	Body             *struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
}

func (p *OutlookProvider) doJSON(ctx context.Context, method, path string, body any, extraHeaders map[string]string, out any) error {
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
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("Outlook 邮件权限不足或已过期，请运行 `cyeam login` 重新登录授权 (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Microsoft Graph HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decode Microsoft Graph response: %w", err)
		}
	}
	return nil
}

func (p *OutlookProvider) ListRecent(ctx context.Context, limit int) ([]Summary, error) {
	if limit <= 0 {
		limit = 20
	}
	q := url.Values{}
	q.Set("$top", fmt.Sprintf("%d", limit))
	q.Set("$orderby", "receivedDateTime desc")
	q.Set("$select", "id,subject,from,receivedDateTime,isRead")

	var resp struct {
		Value []graphMessage `json:"value"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/me/mailFolders/inbox/messages?"+q.Encode(), nil, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(resp.Value))
	for _, m := range resp.Value {
		t, _ := time.Parse(time.RFC3339, m.ReceivedDateTime)
		out = append(out, Summary{
			ID:      m.ID,
			From:    formatGraphRecipient(m.From),
			Subject: m.Subject,
			Date:    t,
			Unread:  !m.IsRead,
		})
	}
	return out, nil
}

func (p *OutlookProvider) Read(ctx context.Context, id string, markRead bool) (*Message, error) {
	if markRead {
		if _, err := p.MarkRead(ctx, []string{id}); err != nil {
			return nil, err
		}
	}
	q := url.Values{}
	q.Set("$select", "id,subject,from,toRecipients,ccRecipients,receivedDateTime,body")
	headers := map[string]string{"Prefer": `outlook.body-content-type="text"`}
	var m graphMessage
	if err := p.doJSON(ctx, http.MethodGet, "/me/messages/"+url.PathEscape(id)+"?"+q.Encode(), nil, headers, &m); err != nil {
		return nil, err
	}
	t, _ := time.Parse(time.RFC3339, m.ReceivedDateTime)
	bodyText := ""
	if m.Body != nil {
		if strings.EqualFold(m.Body.ContentType, "html") {
			bodyText = strings.TrimSpace(stripHTML(m.Body.Content))
		} else {
			bodyText = strings.TrimSpace(m.Body.Content)
		}
	}
	return &Message{
		From:    formatGraphRecipient(m.From),
		To:      formatGraphRecipients(m.ToRecipients),
		Cc:      formatGraphRecipients(m.CcRecipients),
		Subject: m.Subject,
		Date:    t,
		Body:    bodyText,
	}, nil
}

func (p *OutlookProvider) setReadFlag(ctx context.Context, ids []string, isRead bool) ([]string, error) {
	updated := make([]string, 0, len(ids))
	payload := map[string]bool{"isRead": isRead}
	for _, id := range ids {
		if err := p.doJSON(ctx, http.MethodPatch, "/me/messages/"+url.PathEscape(id), payload, nil, nil); err != nil {
			return updated, err
		}
		updated = append(updated, id)
	}
	return updated, nil
}

func (p *OutlookProvider) MarkRead(ctx context.Context, ids []string) ([]string, error) {
	return p.setReadFlag(ctx, ids, true)
}

func (p *OutlookProvider) MarkUnread(ctx context.Context, ids []string) ([]string, error) {
	return p.setReadFlag(ctx, ids, false)
}

func (p *OutlookProvider) MarkAllRead(ctx context.Context) ([]string, error) {
	q := url.Values{}
	q.Set("$filter", "isRead eq false")
	q.Set("$select", "id")
	q.Set("$top", "100")
	var resp struct {
		Value []struct {
			ID string `json:"id"`
		} `json:"value"`
	}
	if err := p.doJSON(ctx, http.MethodGet, "/me/mailFolders/inbox/messages?"+q.Encode(), nil, nil, &resp); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(resp.Value))
	for _, item := range resp.Value {
		if item.ID != "" {
			ids = append(ids, item.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return p.MarkRead(ctx, ids)
}

func (p *OutlookProvider) Send(ctx context.Context, to, cc []string, subject, body string) error {
	toList := make([]graphRecipient, 0, len(to))
	for _, addr := range to {
		toList = append(toList, graphRecipient{EmailAddress: graphEmailAddress{Address: strings.TrimSpace(addr)}})
	}
	ccList := make([]graphRecipient, 0, len(cc))
	for _, addr := range cc {
		ccList = append(ccList, graphRecipient{EmailAddress: graphEmailAddress{Address: strings.TrimSpace(addr)}})
	}
	payload := map[string]any{
		"message": map[string]any{
			"subject": subject,
			"body": map[string]string{
				"contentType": "Text",
				"content":     body,
			},
			"toRecipients": toList,
			"ccRecipients": ccList,
		},
		"saveToSentItems": true,
	}
	return p.doJSON(ctx, http.MethodPost, "/me/sendMail", payload, nil, nil)
}

func formatGraphRecipient(r *graphRecipient) string {
	if r == nil {
		return ""
	}
	if r.EmailAddress.Name != "" && r.EmailAddress.Name != r.EmailAddress.Address {
		return fmt.Sprintf("%s <%s>", r.EmailAddress.Name, r.EmailAddress.Address)
	}
	return r.EmailAddress.Address
}

func formatGraphRecipients(rs []graphRecipient) string {
	parts := make([]string, 0, len(rs))
	for i := range rs {
		if s := formatGraphRecipient(&rs[i]); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}
