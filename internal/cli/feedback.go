package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mnhkahn/cyeam-cli/internal/feedback"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newFeedbackCommand(deps Dependencies) *cobra.Command {
	var (
		title    string
		body     string
		bodyFile string
		kind     string
		contact  string
		dryRun   bool
	)

	cmd := &cobra.Command{
		Use:     "feedback [title]",
		Aliases: []string{"bug"},
		Short:   "Submit a bug report or feature request",
		Long: `Submit feedback for cyeam-cli via PostHog.

Automatically attaches CLI version and OS/Arch metadata without secrets or local paths.`,
		Example: `  cyeam feedback "tv 命令查不到今天的 NBA 赛程"
  cyeam feedback --type feature --title "支持导出 CSV" --body "希望在 tv 命令里支持 CSV 输出"
  cyeam feedback --title "解析失败" --body-file error.txt --contact "me@example.com"
  cyeam feedback "测试预览" --dry-run --pretty`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && strings.TrimSpace(title) != "" {
				return fmt.Errorf("cannot specify both positional title and --title")
			}
			if len(args) > 0 {
				title = strings.Join(args, " ")
			}
			if body != "" && bodyFile != "" {
				return fmt.Errorf("cannot specify both --body and --body-file")
			}

			resolvedBody := body
			if bodyFile != "" {
				data, err := os.ReadFile(bodyFile)
				if err != nil {
					return fmt.Errorf("read --body-file: %w", err)
				}
				resolvedBody = string(data)
			} else if body == "-" {
				data, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return fmt.Errorf("read body from stdin: %w", err)
				}
				resolvedBody = string(data)
			}

			if strings.TrimSpace(title) == "" {
				if body == "-" || !isInteractiveStream(cmd.InOrStdin()) {
					return fmt.Errorf("title is required (pass a title argument or --title)")
				}
				prompted, err := promptFeedbackInput(cmd.InOrStdin(), cmd.ErrOrStderr(), kind, resolvedBody, contact)
				if err != nil {
					return err
				}
				kind = prompted.Type
				title = prompted.Title
				resolvedBody = prompted.Body
				contact = prompted.Contact
			}

			submitter := deps.Feedback
			if submitter == nil {
				submitter = feedback.NewService()
			}

			result, err := submitter.Submit(cmd.Context(), feedback.Input{
				Title:   title,
				Body:    resolvedBody,
				Type:    kind,
				Contact: contact,
				DryRun:  dryRun,
				Version: deps.VersionInfo(),
			})
			if err != nil {
				return err
			}

			pretty, _ := cmd.Flags().GetBool("pretty")
			if pretty {
				return writeFeedbackPretty(deps.Stdout, result)
			}
			enc := json.NewEncoder(deps.Stdout)
			enc.SetEscapeHTML(false)
			return enc.Encode(result)
		},
	}

	cmd.Flags().StringVarP(&title, "title", "t", "", "feedback title (can also be passed as positional argument)")
	cmd.Flags().StringVarP(&body, "body", "b", "", "detailed description (pass '-' to read from stdin)")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "read detailed description from a UTF-8 file")
	cmd.Flags().StringVar(&kind, "type", feedback.TypeBug, "feedback type: bug, feature, or other")
	cmd.Flags().StringVar(&contact, "contact", "", "optional contact info (email, handle, etc.) for follow-up")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview the feedback payload without submitting")
	return cmd
}

type promptedFeedback struct {
	Type    string
	Title   string
	Body    string
	Contact string
}

func isInteractiveStream(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

func promptFeedbackInput(in io.Reader, errOut io.Writer, defaultType, defaultBody, defaultContact string) (promptedFeedback, error) {
	reader := bufio.NewReader(in)
	out := promptedFeedback{
		Type:    defaultType,
		Body:    defaultBody,
		Contact: defaultContact,
	}
	if out.Type == "" {
		out.Type = feedback.TypeBug
	}

	fmt.Fprintf(errOut, "Type (bug/feature/other) [%s]: ", out.Type)
	line, err := readPromptLine(reader)
	if err != nil {
		return out, err
	}
	if line != "" {
		out.Type = line
	}

	fmt.Fprint(errOut, "Title: ")
	line, err = readPromptLine(reader)
	if err != nil {
		return out, err
	}
	out.Title = line
	if out.Title == "" {
		return out, fmt.Errorf("title is required")
	}

	if out.Body == "" {
		fmt.Fprint(errOut, "Description (optional): ")
		line, err = readPromptLine(reader)
		if err != nil {
			return out, err
		}
		out.Body = line
	}

	if out.Contact == "" {
		fmt.Fprint(errOut, "Contact (optional, e.g. email): ")
		line, err = readPromptLine(reader)
		if err != nil {
			return out, err
		}
		out.Contact = line
	}

	return out, nil
}

func readPromptLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func writeFeedbackPretty(out io.Writer, result feedback.Result) error {
	if result.DryRun {
		if _, err := fmt.Fprintf(out, "[dry-run] Would submit feedback\nType:    %s\nTitle:   %s\n", result.Type, result.Title); err != nil {
			return err
		}
		if result.Contact != "" {
			if _, err := fmt.Fprintf(out, "Contact: %s\n", result.Contact); err != nil {
				return err
			}
		}
		if result.Body != "" {
			if _, err := fmt.Fprintf(out, "\n%s\n", result.Body); err != nil {
				return err
			}
		}
		return nil
	}

	if _, err := fmt.Fprintf(out, "Feedback submitted\n"); err != nil {
		return err
	}
	if result.FeedbackID != "" {
		_, err := fmt.Fprintf(out, "ID: %s\n", result.FeedbackID)
		return err
	}
	return nil
}
