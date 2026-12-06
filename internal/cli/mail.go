package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/mnhkahn/cyeam-cli/internal/mail"
	"github.com/mnhkahn/cyeam-cli/internal/output"
	"github.com/spf13/cobra"
)

func newMailCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mail",
		Short: "Read and send email via Outlook/Gmail/Zoho OAuth2, Apple Mail, or IMAP/SMTP",
		Long: `Read and send email across OAuth2-connected mailboxes (Outlook, Gmail, Zoho),
Apple Mail local cache, and IMAP/SMTP accounts configured in ~/.cyeam/mail.json.

Quick OAuth2 login:
  cyeam mail login outlook
  cyeam mail login gmail --client-id <id>
  cyeam mail login zoho --client-id <id> --client-secret <secret> [--region com|com.cn]`,
	}
	cmd.AddCommand(newMailLoginCommand())
	cmd.AddCommand(newMailLogoutCommand())
	cmd.AddCommand(newMailAccountsCommand())
	cmd.AddCommand(newMailLocalCommand())
	cmd.AddCommand(newMailListCommand())
	cmd.AddCommand(newMailReadCommand())
	cmd.AddCommand(newMailSendCommand())
	cmd.AddCommand(newMailMarkReadCommand())
	cmd.AddCommand(newMailMarkAllReadCommand())
	cmd.AddCommand(newMailMarkUnreadCommand())
	return cmd
}

func newMailLoginCommand() *cobra.Command {
	var name, clientID, clientSecret, region string
	var port int
	cmd := &cobra.Command{
		Use:   "login <outlook|gmail|zoho>",
		Short: "Authorize an Outlook, Gmail, or Zoho mailbox via browser OAuth2 with auto-refresh",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			provider := strings.ToLower(strings.TrimSpace(args[0]))
			switch provider {
			case "outlook", "microsoft":
				tok, err := mail.LoginOutlook(cmd.Context(), mail.OutlookLoginOptions{
					Name:     name,
					ClientID: clientID,
					Port:     port,
				}, cmd.OutOrStdout(), cmd.ErrOrStderr())
				if err != nil {
					return err
				}
				if tok == nil {
					return nil
				}
				body, _ := json.Marshal(map[string]any{
					"account":  tok.Name,
					"provider": tok.Provider,
					"email":    tok.Email,
					"loggedIn": true,
				})
				return output.WriteJSON(cmd.OutOrStdout(), body)
			case "gmail", "google":
				tok, err := mail.LoginGmail(cmd.Context(), mail.GmailLoginOptions{
					Name:         name,
					ClientID:     clientID,
					ClientSecret: clientSecret,
					Port:         port,
				}, cmd.OutOrStdout(), cmd.ErrOrStderr())
				if err != nil {
					return err
				}
				body, _ := json.Marshal(map[string]any{
					"account":  tok.Name,
					"provider": tok.Provider,
					"email":    tok.Email,
					"loggedIn": true,
				})
				return output.WriteJSON(cmd.OutOrStdout(), body)
			case "zoho":
				tok, err := mail.LoginZoho(cmd.Context(), mail.ZohoLoginOptions{
					Name:         name,
					Region:       region,
					ClientID:     clientID,
					ClientSecret: clientSecret,
					Port:         port,
				}, cmd.OutOrStdout(), cmd.ErrOrStderr())
				if err != nil {
					return err
				}
				body, _ := json.Marshal(map[string]any{
					"account":  tok.Name,
					"provider": tok.Provider,
					"email":    tok.Email,
					"region":   tok.Region,
					"loggedIn": true,
				})
				return output.WriteJSON(cmd.OutOrStdout(), body)
			default:
				return fmt.Errorf("unsupported provider %q (supported: outlook, gmail, zoho)", provider)
			}
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "account alias (defaults to provider name)")
	cmd.Flags().StringVar(&clientID, "client-id", "", "OAuth client ID (or CYEAM_OUTLOOK_CLIENT_ID / CYEAM_GMAIL_CLIENT_ID / CYEAM_ZOHO_CLIENT_ID)")
	cmd.Flags().StringVar(&clientSecret, "client-secret", "", "OAuth client secret (or CYEAM_GMAIL_CLIENT_SECRET / CYEAM_ZOHO_CLIENT_SECRET)")
	cmd.Flags().StringVar(&region, "region", "", "Zoho region domain suffix (com, com.cn, eu, in, com.au, jp)")
	cmd.Flags().IntVar(&port, "port", 0, "local loopback callback port (0 = random for Gmail, 8765 default for Zoho)")
	return cmd
}

func newMailLogoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout <account>",
		Short: "Remove stored OAuth2 credentials for a mail account",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			if strings.EqualFold(name, "outlook") || strings.EqualFold(name, "microsoft") {
				return fmt.Errorf("Outlook shares the Microsoft account token; run `cyeam logout` to sign out")
			}
			if err := mail.DeleteOAuthToken(name); err != nil {
				return err
			}
			body, _ := json.Marshal(map[string]any{
				"account":   name,
				"loggedOut": true,
			})
			return output.WriteJSON(cmd.OutOrStdout(), body)
		},
	}
}

func newMailAccountsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "accounts",
		Short: "List all OAuth2-connected and IMAP-configured mail accounts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			accounts, err := mail.ListAllAccounts()
			if err != nil {
				return err
			}
			body, _ := json.Marshal(map[string]any{
				"count":    len(accounts),
				"accounts": accounts,
			})
			return output.WriteJSON(cmd.OutOrStdout(), body)
		},
	}
}

func newMailListCommand() *cobra.Command {
	var limit int
	var all bool
	cmd := &cobra.Command{
		Use:   "list [account]",
		Short: "List recent messages in an account's INBOX",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var providers []mail.Provider
			if all {
				var err error
				providers, err = mail.ResolveAllProviders()
				if err != nil {
					return err
				}
			} else {
				if len(args) == 0 {
					return fmt.Errorf("account is required unless --all is used")
				}
				p, err := mail.ResolveProvider(args[0])
				if err != nil {
					return err
				}
				providers = []mail.Provider{p}
			}

			result := make([]map[string]any, 0, len(providers))
			successCount := 0
			var lastErr error
			for _, p := range providers {
				msgs, err := p.ListRecent(cmd.Context(), limit)
				if err != nil {
					lastErr = err
					if !all {
						return err
					}
					result = append(result, map[string]any{
						"account":  p.Name(),
						"count":    0,
						"messages": []mail.Summary{},
						"error":    err.Error(),
					})
					continue
				}
				successCount++
				result = append(result, map[string]any{
					"account":  p.Name(),
					"count":    len(msgs),
					"messages": msgs,
				})
			}
			if all && successCount == 0 && lastErr != nil {
				return lastErr
			}

			var body []byte
			if all {
				body, _ = json.Marshal(map[string]any{"results": result})
			} else {
				body, _ = json.Marshal(result[0])
			}
			return output.WriteJSON(cmd.OutOrStdout(), body)
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "max number of messages to list")
	cmd.Flags().BoolVar(&all, "all", false, "list messages from all connected/configured accounts")
	return cmd
}

func newMailReadCommand() *cobra.Command {
	var markRead bool
	cmd := &cobra.Command{
		Use:   "read <account> <id-or-uid>",
		Short: "Read a single message by ID or UID",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := mail.ResolveProvider(args[0])
			if err != nil {
				return err
			}
			msg, err := p.Read(cmd.Context(), args[1], markRead)
			if err != nil {
				return err
			}
			body, _ := json.Marshal(msg)
			return output.WriteJSON(cmd.OutOrStdout(), body)
		},
	}
	cmd.Flags().BoolVar(&markRead, "mark-read", false, "mark message as read after reading")
	return cmd
}

func parseIDArgs(args []string, uidsFlag string) ([]string, error) {
	if len(args) == 2 {
		return []string{strings.TrimSpace(args[1])}, nil
	}
	if uidsFlag != "" {
		var ids []string
		for _, s := range strings.Split(uidsFlag, ",") {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				ids = append(ids, trimmed)
			}
		}
		if len(ids) > 0 {
			return ids, nil
		}
	}
	return nil, fmt.Errorf("id or uid is required, either as argument or via --uids")
}

func newMailMarkReadCommand() *cobra.Command {
	var uids string
	cmd := &cobra.Command{
		Use:   "mark-read <account> [id-or-uid]",
		Short: "Mark messages as read by ID or UID",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := mail.ResolveProvider(args[0])
			if err != nil {
				return err
			}
			idList, err := parseIDArgs(args, uids)
			if err != nil {
				return err
			}
			updated, err := p.MarkRead(cmd.Context(), idList)
			if err != nil {
				return err
			}
			result := make([]map[string]any, 0, len(updated))
			for _, id := range updated {
				result = append(result, map[string]any{
					"account": p.Name(),
					"id":      id,
					"read":    true,
				})
			}
			var body []byte
			if len(result) == 1 {
				body, _ = json.Marshal(result[0])
			} else {
				body, _ = json.Marshal(map[string]any{
					"results":   result,
					"requested": len(idList),
					"updated":   len(updated),
				})
			}
			return output.WriteJSON(cmd.OutOrStdout(), body)
		},
	}
	cmd.Flags().StringVar(&uids, "uids", "", "comma-separated list of IDs/UIDs")
	return cmd
}

func newMailMarkAllReadCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "mark-all-read <account>",
		Short: "Mark all unread INBOX messages as read",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := mail.ResolveProvider(args[0])
			if err != nil {
				return err
			}
			updated, err := p.MarkAllRead(cmd.Context())
			if err != nil {
				return err
			}
			body, _ := json.Marshal(map[string]any{
				"account": p.Name(),
				"read":    true,
				"updated": len(updated),
				"ids":     updated,
			})
			return output.WriteJSON(cmd.OutOrStdout(), body)
		},
	}
}

func newMailMarkUnreadCommand() *cobra.Command {
	var uids string
	cmd := &cobra.Command{
		Use:   "mark-unread <account> [id-or-uid]",
		Short: "Mark messages as unread by ID or UID",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := mail.ResolveProvider(args[0])
			if err != nil {
				return err
			}
			idList, err := parseIDArgs(args, uids)
			if err != nil {
				return err
			}
			updated, err := p.MarkUnread(cmd.Context(), idList)
			if err != nil {
				return err
			}
			result := make([]map[string]any, 0, len(updated))
			for _, id := range updated {
				result = append(result, map[string]any{
					"account": p.Name(),
					"id":      id,
					"read":    false,
				})
			}
			var body []byte
			if len(result) == 1 {
				body, _ = json.Marshal(result[0])
			} else {
				body, _ = json.Marshal(map[string]any{
					"results":   result,
					"requested": len(idList),
					"updated":   len(updated),
				})
			}
			return output.WriteJSON(cmd.OutOrStdout(), body)
		},
	}
	cmd.Flags().StringVar(&uids, "uids", "", "comma-separated list of IDs/UIDs")
	return cmd
}

func newMailSendCommand() *cobra.Command {
	var to, cc []string
	var subject, body, bodyFile string
	cmd := &cobra.Command{
		Use:   "send <account>",
		Short: "Send a message via OAuth2 provider or SMTP",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := mail.ResolveProvider(args[0])
			if err != nil {
				return err
			}
			if len(to) == 0 {
				return fmt.Errorf("--to is required")
			}
			text := body
			if bodyFile != "" {
				data, err := os.ReadFile(bodyFile)
				if err != nil {
					return fmt.Errorf("read --body-file: %w", err)
				}
				text = string(data)
			}
			if err := p.Send(cmd.Context(), to, cc, subject, text); err != nil {
				return err
			}
			out, _ := json.Marshal(map[string]any{
				"account": p.Name(),
				"to":      to,
				"sent":    true,
			})
			return output.WriteJSON(cmd.OutOrStdout(), out)
		},
	}
	cmd.Flags().StringSliceVar(&to, "to", nil, "recipient address (repeatable)")
	cmd.Flags().StringSliceVar(&cc, "cc", nil, "cc address (repeatable)")
	cmd.Flags().StringVar(&subject, "subject", "", "message subject")
	cmd.Flags().StringVar(&body, "body", "", "message body text")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "read body from a file instead of --body")
	return cmd
}
