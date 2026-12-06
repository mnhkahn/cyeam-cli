package mail

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOAuthTokenStoreLoadAndAutoRefreshRotation(t *testing.T) {
	t.Setenv("CYEAM_AUTH_DIR", t.TempDir())

	refreshCalled := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshCalled++
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "old-refresh" {
			t.Fatalf("unexpected refresh form: %v", r.Form)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "new-access",
			"refresh_token": "rotated-refresh",
			"expires_in":    3600,
		})
	}))
	defer srv.Close()

	initial := OAuthToken{
		Name:         "gmail-test",
		Provider:     "gmail",
		Email:        "me@gmail.com",
		ClientID:     "cid",
		ClientSecret: "csec",
		TokenURL:     srv.URL,
		AccessToken:  "expired-access",
		RefreshToken: "old-refresh",
		Expiry:       time.Now().Add(-5 * time.Minute).Unix(),
	}
	if err := StoreOAuthToken(initial); err != nil {
		t.Fatalf("StoreOAuthToken: %v", err)
	}

	got, err := RefreshOAuthTokenIfNeeded(context.Background(), "gmail-test", srv.Client())
	if err != nil {
		t.Fatalf("RefreshOAuthTokenIfNeeded: %v", err)
	}
	if got.AccessToken != "new-access" || got.RefreshToken != "rotated-refresh" {
		t.Fatalf("unexpected refreshed token: %+v", got)
	}
	if refreshCalled != 1 {
		t.Fatalf("expected 1 refresh call, got %d", refreshCalled)
	}

	// Second call should reuse cached non-expired token without hitting server again.
	got2, err := RefreshOAuthTokenIfNeeded(context.Background(), "gmail-test", srv.Client())
	if err != nil {
		t.Fatalf("second RefreshOAuthTokenIfNeeded: %v", err)
	}
	if got2.AccessToken != "new-access" || refreshCalled != 1 {
		t.Fatalf("expected cached token reuse, calls=%d", refreshCalled)
	}

	// Delete should remove both token and account index entry.
	if err := DeleteOAuthToken("gmail-test"); err != nil {
		t.Fatalf("DeleteOAuthToken: %v", err)
	}
	if _, err := LoadOAuthToken("gmail-test"); err == nil {
		t.Fatalf("expected error loading deleted token")
	}
}

func TestOutlookProviderListReadMarkAndSend(t *testing.T) {
	var patched bool
	var sent bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ms-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/me/mailFolders/inbox/messages"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"value": []map[string]any{
					{
						"id":               "m1",
						"subject":          "月度账单",
						"from":             map[string]any{"emailAddress": map[string]string{"name": "银行", "address": "bill@example.com"}},
						"receivedDateTime": "2026-12-06T01:00:00Z",
						"isRead":           false,
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/me/messages/m1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "m1",
				"subject":          "月度账单",
				"from":             map[string]any{"emailAddress": map[string]string{"name": "银行", "address": "bill@example.com"}},
				"toRecipients":     []map[string]any{{"emailAddress": map[string]string{"address": "me@outlook.com"}}},
				"receivedDateTime": "2026-12-06T01:00:00Z",
				"body":             map[string]string{"contentType": "text", "content": "本月账单 100 元"},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/me/messages/m1":
			patched = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/me/sendMail":
			sent = true
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	p := &OutlookProvider{
		name:        "outlook",
		baseURL:     srv.URL,
		tokenSource: func(context.Context) (string, error) { return "ms-token", nil },
		httpClient:  srv.Client(),
	}

	msgs, err := p.ListRecent(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if len(msgs) != 1 || msgs[0].ID != "m1" || !msgs[0].Unread || msgs[0].Subject != "月度账单" {
		t.Fatalf("unexpected msgs: %+v", msgs)
	}

	m, err := p.Read(context.Background(), "m1", true)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !patched || m.Body != "本月账单 100 元" {
		t.Fatalf("unexpected Read result: patched=%v msg=%+v", patched, m)
	}

	if err := p.Send(context.Background(), []string{"a@b.com"}, nil, "Hi", "Body"); err != nil || !sent {
		t.Fatalf("Send failed: err=%v sent=%v", err, sent)
	}
}

func TestGmailProviderListReadAndBatchModify(t *testing.T) {
	rawRFC822 := "From: Alice <alice@example.com>\r\nTo: me@gmail.com\r\nSubject: Hello Gmail\r\nDate: Sun, 06 Dec 2026 08:00:00 +0800\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\nGmail body text"
	encodedRaw := base64.RawURLEncoding.EncodeToString([]byte(rawRFC822))

	var batchModified bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/users/me/messages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": []map[string]string{{"id": "g1"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/users/me/messages/g1" && r.URL.Query().Get("format") == "metadata":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":       "g1",
				"labelIds": []string{"INBOX", "UNREAD"},
				"payload": map[string]any{
					"headers": []map[string]string{
						{"name": "From", "value": "Alice <alice@example.com>"},
						{"name": "Subject", "value": "Hello Gmail"},
						{"name": "Date", "value": "Sun, 06 Dec 2026 08:00:00 +0800"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/users/me/messages/g1" && r.URL.Query().Get("format") == "raw":
			_ = json.NewEncoder(w).Encode(map[string]string{"raw": encodedRaw})
		case r.Method == http.MethodPost && r.URL.Path == "/users/me/messages/batchModify":
			batchModified = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected Gmail request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	p := &GmailProvider{
		name:        "gmail",
		baseURL:     srv.URL,
		tokenSource: func(context.Context) (string, error) { return "g-token", nil },
		httpClient:  srv.Client(),
	}

	msgs, err := p.ListRecent(context.Background(), 5)
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if len(msgs) != 1 || msgs[0].ID != "g1" || !msgs[0].Unread || msgs[0].Subject != "Hello Gmail" {
		t.Fatalf("unexpected Gmail msgs: %+v", msgs)
	}

	msg, err := p.Read(context.Background(), "g1", true)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !batchModified || msg.Body != "Gmail body text" {
		t.Fatalf("unexpected Gmail read: batchModified=%v msg=%+v", batchModified, msg)
	}
}

func TestZohoProviderListReadAndMarkRead(t *testing.T) {
	var marked bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Zoho-oauthtoken z-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/accounts/acc1/folders":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{{"folderId": "f1", "folderName": "Inbox", "folderType": "Inbox"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/accounts/acc1/messages/view":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{
					{
						"messageId":    "z1",
						"folderId":     "f1",
						"sender":       "Zoho Sender",
						"fromAddress":  "sender@zoho.com",
						"subject":      "Zoho 通知",
						"receivedTime": "1796520000000",
						"status":       "0",
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/accounts/acc1/folders/f1/messages/z1/details":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]string{
					"fromAddress": "sender@zoho.com",
					"toAddress":   "me@cyeam.com",
					"subject":     "Zoho 通知",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/accounts/acc1/folders/f1/messages/z1/content":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]string{"content": "<p>Zoho 正文</p>"},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/accounts/acc1/updatemessage":
			marked = true
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected Zoho request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	p := &ZohoProvider{
		name:    "zoho",
		apiBase: srv.URL,
		tokenFetch: func(context.Context) (OAuthToken, error) {
			return OAuthToken{Name: "zoho", Provider: "zoho", AccountID: "acc1", Email: "me@cyeam.com", AccessToken: "z-token"}, nil
		},
		httpClient: srv.Client(),
	}

	msgs, err := p.ListRecent(context.Background(), 5)
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if len(msgs) != 1 || msgs[0].ID != "z1" || !msgs[0].Unread || msgs[0].Subject != "Zoho 通知" {
		t.Fatalf("unexpected Zoho msgs: %+v", msgs)
	}

	msg, err := p.Read(context.Background(), "z1", true)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !marked || msg.Body != "Zoho 正文" {
		t.Fatalf("unexpected Zoho read: marked=%v msg=%+v", marked, msg)
	}
}
