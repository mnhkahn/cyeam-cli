package mail

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Provider is the unified mailbox backend implemented by Outlook (Microsoft Graph),
// Gmail (Gmail API), Zoho Mail (Zoho API), and IMAP/SMTP.
type Provider interface {
	Name() string
	ListRecent(ctx context.Context, limit int) ([]Summary, error)
	Read(ctx context.Context, id string, markRead bool) (*Message, error)
	MarkRead(ctx context.Context, ids []string) ([]string, error)
	MarkUnread(ctx context.Context, ids []string) ([]string, error)
	MarkAllRead(ctx context.Context) ([]string, error)
	Send(ctx context.Context, to, cc []string, subject, body string) error
}

// AccountInfo describes one configured or OAuth-connected mailbox without exposing secrets.
type AccountInfo struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Email    string `json:"email,omitempty"`
	Region   string `json:"region,omitempty"`
}

// IMAPProvider adapts an IMAP/SMTP Account to the unified Provider interface.
type IMAPProvider struct {
	account Account
}

func NewIMAPProvider(acc Account) *IMAPProvider {
	return &IMAPProvider{account: acc}
}

func (p *IMAPProvider) Name() string { return p.account.Name }

func (p *IMAPProvider) ListRecent(_ context.Context, limit int) ([]Summary, error) {
	cl, err := Dial(p.account)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	return cl.ListRecent(limit)
}

func (p *IMAPProvider) Read(_ context.Context, id string, markRead bool) (*Message, error) {
	uid, err := parseIMAPUID(id)
	if err != nil {
		return nil, err
	}
	cl, err := Dial(p.account)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	if markRead {
		if _, err := cl.MarkRead([]uint32{uid}); err != nil {
			return nil, err
		}
	}
	raw, err := cl.FetchRaw(uid)
	if err != nil {
		return nil, err
	}
	return ParseMessage(strings.NewReader(string(raw)))
}

func (p *IMAPProvider) MarkRead(_ context.Context, ids []string) ([]string, error) {
	uids, err := parseIMAPUIDs(ids)
	if err != nil {
		return nil, err
	}
	cl, err := Dial(p.account)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	updated, err := cl.MarkRead(uids)
	if err != nil {
		return nil, err
	}
	return formatIMAPUIDs(updated), nil
}

func (p *IMAPProvider) MarkUnread(_ context.Context, ids []string) ([]string, error) {
	uids, err := parseIMAPUIDs(ids)
	if err != nil {
		return nil, err
	}
	cl, err := Dial(p.account)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	updated, err := cl.MarkUnread(uids)
	if err != nil {
		return nil, err
	}
	return formatIMAPUIDs(updated), nil
}

func (p *IMAPProvider) MarkAllRead(_ context.Context) ([]string, error) {
	cl, err := Dial(p.account)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	updated, err := cl.MarkAllRead()
	if err != nil {
		return nil, err
	}
	return formatIMAPUIDs(updated), nil
}

func (p *IMAPProvider) Send(_ context.Context, to, cc []string, subject, body string) error {
	return Send(p.account, to, cc, subject, body)
}

func parseIMAPUID(raw string) (uint32, error) {
	u, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid uid %q: %w", raw, err)
	}
	return uint32(u), nil
}

func parseIMAPUIDs(raws []string) ([]uint32, error) {
	out := make([]uint32, 0, len(raws))
	for _, r := range raws {
		u, err := parseIMAPUID(r)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}

func formatIMAPUIDs(uids []uint32) []string {
	out := make([]string, len(uids))
	for i, u := range uids {
		out[i] = strconv.FormatUint(uint64(u), 10)
	}
	return out
}
