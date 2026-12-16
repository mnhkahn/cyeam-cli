package cli

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/mnhkahn/cyeam-cli/internal/asr"
	"github.com/mnhkahn/cyeam-cli/internal/auth"
	"github.com/mnhkahn/cyeam-cli/internal/output"
	"github.com/mnhkahn/cyeam-cli/internal/trello"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newTrelloCommand(service HomeworkService) *cobra.Command {
	cmd := &cobra.Command{Use: "trello", Short: "Manage Trello boards, lists, and task cards"}
	cmd.AddCommand(
		newTrelloLoginCommand(),
		newTrelloStatusCommand(),
		newTrelloLogoutCommand(),
		newTrelloBoardsCommand(),
		newTrelloListsCommand(),
		newTrelloCardsCommand(),
		newTrelloStatusChangesCommand(),
		newTrelloHomeworkCommand(),
		newTrelloBoardCommand(),
		newTrelloListCommand(),
		newTrelloCardCommand(service),
		newTrelloWebhookCommand(),
	)
	return cmd
}

func getTrelloClient(ctx context.Context) (*trello.Client, error) { return trello.NewDefault(ctx) }
func writeTrelloJSON(cmd *cobra.Command, data []byte) error {
	return output.WriteJSON(cmd.OutOrStdout(), data)
}

func newTrelloLoginCommand() *cobra.Command {
	var apiKey string
	cmd := &cobra.Command{Use: "login", Short: "Authorize Trello and store credentials securely", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		apiKey = strings.TrimSpace(apiKey)
		if apiKey == "" {
			apiKey = strings.TrimSpace(os.Getenv("TRELLO_API_KEY"))
		}
		if apiKey == "" {
			if stored, err := trello.LoadCredentials(); err == nil {
				apiKey = stored.APIKey
			}
		}
		if apiKey == "" {
			return fmt.Errorf("API key is required: cyeam trello login --key <api-key>")
		}

		authorizationURL := trello.AuthorizationURL(apiKey)
		fmt.Fprintf(os.Stdout, "Authorize cyeam in Trello:\n%s\n\n", authorizationURL)
		if err := auth.OpenBrowser(authorizationURL); err != nil {
			fmt.Fprintf(os.Stderr, "Could not open a browser automatically: %v\n", err)
		}
		token, err := readSecretLine(os.Stdin, os.Stdout, "Paste the token shown after authorization: ")
		if err != nil {
			return err
		}
		credentials := trello.Credentials{APIKey: apiKey, Token: strings.TrimSpace(token)}
		if credentials.Token == "" {
			return fmt.Errorf("token is required")
		}
		client := trello.New(credentials)
		member, err := client.Member(cmd.Context())
		if err != nil {
			return fmt.Errorf("validate Trello credentials: %w", err)
		}
		if err := trello.StoreCredentials(credentials); err != nil {
			return fmt.Errorf("store Trello credentials: %w", err)
		}
		var identity struct {
			FullName string `json:"fullName"`
			Username string `json:"username"`
		}
		_ = json.Unmarshal(member, &identity)
		if identity.Username != "" {
			fmt.Fprintf(os.Stdout, "Trello login successful: %s (@%s)\n", identity.FullName, identity.Username)
		} else {
			fmt.Fprintln(os.Stdout, "Trello login successful.")
		}
		if os.Getenv("TRELLO_API_KEY") != "" || os.Getenv("TRELLO_TOKEN") != "" {
			fmt.Fprintln(os.Stdout, "Note: unset TRELLO_API_KEY and TRELLO_TOKEN to use the newly stored credentials.")
		}
		return nil
	}}
	cmd.Flags().StringVar(&apiKey, "key", "", "Trello Power-Up API key")
	return cmd
}

func newTrelloStatusCommand() *cobra.Command {
	return &cobra.Command{Use: "status", Short: "Show Trello login status", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		session, err := trello.ResolveSession(cmd.Context())
		if err != nil {
			data, _ := json.Marshal(map[string]any{"logged_in": false, "message": err.Error()})
			return writeTrelloJSON(cmd, data)
		}
		member, err := session.Client().Member(cmd.Context())
		if err != nil {
			return fmt.Errorf("validate stored Trello credentials: %w", err)
		}
		var identity any
		if err := json.Unmarshal(member, &identity); err != nil {
			return err
		}
		result := map[string]any{"logged_in": true, "source": session.Source, "member": identity}
		if session.BoardID != "" {
			result["board_id"] = session.BoardID
			result["board_name"] = session.BoardName
		}
		data, _ := json.Marshal(result)
		return writeTrelloJSON(cmd, data)
	}}
}

func newTrelloLogoutCommand() *cobra.Command {
	return &cobra.Command{Use: "logout", Short: "Delete stored Trello credentials", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if err := trello.DeleteCredentials(); err != nil {
			return err
		}
		message := "Manually stored Trello credentials deleted. Run `cyeam logout` to stop restoring the CNote connection with Microsoft."
		if os.Getenv("TRELLO_API_KEY") != "" || os.Getenv("TRELLO_TOKEN") != "" {
			message += " Environment variables are still set and continue to override stored credentials."
		}
		_, err := fmt.Fprintln(cmd.OutOrStdout(), message)
		return err
	}}
}

func readSecretLine(in *os.File, out io.Writer, prompt string) (string, error) {
	if _, err := fmt.Fprint(out, prompt); err != nil {
		return "", err
	}
	if term.IsTerminal(int(in.Fd())) {
		data, err := term.ReadPassword(int(in.Fd()))
		_, _ = fmt.Fprintln(out)
		return string(data), err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func newTrelloBoardsCommand() *cobra.Command {
	return &cobra.Command{Use: "boards", Short: "List accessible boards", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Boards(cmd.Context())
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}

func newTrelloListsCommand() *cobra.Command {
	return &cobra.Command{Use: "lists <board-id>", Short: "List a board's status lists", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Lists(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}

func newTrelloCardsCommand() *cobra.Command {
	var listID, boardID string
	var today bool
	cmd := &cobra.Command{Use: "cards", Short: "List cards from one list or board", RunE: func(cmd *cobra.Command, _ []string) error {
		if (listID == "") == (boardID == "") {
			return fmt.Errorf("set exactly one of --list or --board")
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		var data []byte
		if listID != "" {
			data, err = client.ListCards(cmd.Context(), listID)
		} else {
			data, err = client.BoardCards(cmd.Context(), boardID)
		}
		if err != nil {
			return err
		}
		if today {
			data, err = filterTodayCards(data, time.Now())
			if err != nil {
				return err
			}
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&listID, "list", "", "list ID")
	cmd.Flags().StringVar(&boardID, "board", "", "board ID")
	cmd.Flags().BoolVar(&today, "today", false, "only cards due today in the local timezone")
	return cmd
}

func filterTodayCards(data []byte, now time.Time) ([]byte, error) {
	return filterCardsDueOn(data, now.In(now.Location()))
}

// filterCardsDueOn keeps open cards whose due date falls on day's local date.
func filterCardsDueOn(data []byte, day time.Time) ([]byte, error) {
	start, end, err := localDayRange(day.Format(time.DateOnly), day)
	if err != nil {
		return nil, err
	}
	return filterCardsDueBetween(data, start, end)
}

// end is exclusive; preserve complete card objects for model input.
func filterCardsDueBetween(data []byte, start, end time.Time) ([]byte, error) {
	var rawCards []json.RawMessage
	if err := json.Unmarshal(data, &rawCards); err != nil {
		return nil, err
	}
	result := make([]json.RawMessage, 0)
	for _, raw := range rawCards {
		var card struct {
			Due    string `json:"due"`
			Closed bool   `json:"closed"`
		}
		if err := json.Unmarshal(raw, &card); err != nil {
			return nil, err
		}
		due, err := time.Parse(time.RFC3339, card.Due)
		if err != nil {
			continue
		}
		if !card.Closed && !due.Before(start) && due.Before(end) {
			result = append(result, raw)
		}
	}
	return json.Marshal(result)
}

type trelloStatusChange struct {
	CardID         string `json:"card_id"`
	CardName       string `json:"card_name"`
	FromListID     string `json:"from_list_id"`
	FromListName   string `json:"from_list_name"`
	ToListID       string `json:"to_list_id"`
	ToListName     string `json:"to_list_name"`
	ChangedAt      string `json:"changed_at"`
	ChangedAtLocal string `json:"changed_at_local"`
	MemberID       string `json:"member_id,omitempty"`
	MemberName     string `json:"member_name,omitempty"`
}

func parseTrelloStatusChanges(data []byte, toListID string, location *time.Location) ([]trelloStatusChange, error) {
	var actions []struct {
		Type string `json:"type"`
		Date string `json:"date"`
		Data struct {
			Card struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"card"`
			ListBefore struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"listBefore"`
			ListAfter struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"listAfter"`
		} `json:"data"`
		MemberCreator struct {
			ID       string `json:"id"`
			FullName string `json:"fullName"`
			Username string `json:"username"`
		} `json:"memberCreator"`
	}
	if err := json.Unmarshal(data, &actions); err != nil {
		return nil, err
	}
	result := make([]trelloStatusChange, 0, len(actions))
	for _, action := range actions {
		if action.Type != "updateCard" || action.Data.ListBefore.ID == "" || action.Data.ListAfter.ID == "" {
			continue
		}
		if toListID != "" && action.Data.ListAfter.ID != toListID {
			continue
		}
		memberName := action.MemberCreator.FullName
		if memberName == "" {
			memberName = action.MemberCreator.Username
		}
		changedAtLocal := ""
		if changedAt, err := time.Parse(time.RFC3339Nano, action.Date); err == nil {
			changedAtLocal = changedAt.In(location).Format(time.RFC3339)
		}
		result = append(result, trelloStatusChange{
			CardID:         action.Data.Card.ID,
			CardName:       action.Data.Card.Name,
			FromListID:     action.Data.ListBefore.ID,
			FromListName:   action.Data.ListBefore.Name,
			ToListID:       action.Data.ListAfter.ID,
			ToListName:     action.Data.ListAfter.Name,
			ChangedAt:      action.Date,
			ChangedAtLocal: changedAtLocal,
			MemberID:       action.MemberCreator.ID,
			MemberName:     memberName,
		})
	}
	return result, nil
}

func localDayRange(day string, now time.Time) (time.Time, time.Time, error) {
	location := now.Location()
	if day == "" {
		day = now.In(location).Format(time.DateOnly)
	}
	start, err := time.ParseInLocation(time.DateOnly, day, location)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("--date must use YYYY-MM-DD: %w", err)
	}
	return start, start.AddDate(0, 0, 1), nil
}

func newTrelloStatusChangesCommand() *cobra.Command {
	var boardID, day, toListID string
	var limit int
	cmd := &cobra.Command{Use: "status-changes", Short: "List card status changes for one local day", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if boardID == "" {
			return fmt.Errorf("--board is required")
		}
		if limit < 1 || limit > 1000 {
			return fmt.Errorf("--limit must be between 1 and 1000")
		}
		start, end, err := localDayRange(day, time.Now())
		if err != nil {
			return err
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.BoardStatusChanges(cmd.Context(), boardID, start.Format(time.RFC3339), end.Format(time.RFC3339), limit)
		if err != nil {
			return err
		}
		changes, err := parseTrelloStatusChanges(data, toListID, start.Location())
		if err != nil {
			return err
		}
		body, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, body)
	}}
	cmd.Flags().StringVar(&boardID, "board", "", "board ID")
	cmd.Flags().StringVar(&day, "date", "", "local date in YYYY-MM-DD; defaults to today")
	cmd.Flags().StringVar(&toListID, "to-list", "", "only changes moved into this list ID")
	cmd.Flags().IntVar(&limit, "limit", 1000, "maximum status changes (1-1000)")
	return cmd
}

// trelloWithRetry reruns fn on failure, which keeps one flaky request from
// aborting the whole homework report.
func trelloWithRetry[T any](ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		var result T
		result, err = fn(ctx)
		if err == nil || ctx.Err() != nil {
			return result, err
		}
		if attempt+1 < 3 {
			select {
			case <-ctx.Done():
				return zero, ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
			}
		}
	}
	return zero, err
}

func sanitizeTrelloFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':':
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." {
		return "_"
	}
	return name
}

type trelloHomeworkAttachment struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	MIMEType         string `json:"mime_type,omitempty"`
	HomeworkPhotoURL string `json:"homework_photo_url,omitempty"`
	SavedTo          string `json:"saved_to,omitempty"`
	SizeBytes        int    `json:"size_bytes,omitempty"`
	Transcript       string `json:"transcript,omitempty"`
	TranscriptError  string `json:"transcript_error,omitempty"`
	Error            string `json:"error,omitempty"`
}

// homeworkTranscriber 识别作业录音；测试可替换。
var homeworkTranscriber asr.Transcriber = asr.NewClient()

const maxTranscriptAudioBytes = 15 << 20

// isEnglishHomeworkCard 按卡片标题、学科或机器可读类型判断是否英语作业。
func isEnglishHomeworkCard(name, desc string) bool {
	return strings.Contains(name, "英语") ||
		parseHomeworkSubject(desc) == "英语" ||
		strings.Contains(desc, "作业类型：阅读英语") ||
		strings.Contains(desc, "作业类型：背单词")
}

// isHomeworkAudio 按提交录音命名前缀、MIME 类型和扩展名识别音频附件；
// Trello 会把 m4a 标记为 video/mp4，不能只看 MIME。
func isHomeworkAudio(name, mimeType string) bool {
	if strings.HasPrefix(name, "homework-audio-") || strings.HasPrefix(mimeType, "audio/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".m4a", ".mp3", ".wav", ".webm", ".ogg", ".aac", ".flac", ".amr", ".3gp", ".opus":
		return true
	}
	return false
}

// transcribeHomeworkAudio 识别已下载的录音，把文本或失败原因写回附件条目。
func transcribeHomeworkAudio(ctx context.Context, item *trelloHomeworkAttachment, audio []byte) {
	if len(audio) > maxTranscriptAudioBytes {
		item.TranscriptError = "audio exceeds the 15 MiB ASR limit"
		return
	}
	result, err := trelloWithRetry(ctx, func(ctx context.Context) (*asr.Result, error) {
		return homeworkTranscriber.Transcribe(ctx, item.Name, audio)
	})
	if err != nil {
		item.TranscriptError = err.Error()
		return
	}
	item.Transcript = result.Text
}

type trelloHomeworkCard struct {
	Description  string                     `json:"desc"`
	Actions      json.RawMessage            `json:"actions,omitempty"`
	ActionsError string                     `json:"actions_error,omitempty"`
	ID           string                     `json:"id"`
	Name         string                     `json:"name"`
	Subject      string                     `json:"subject,omitempty"`
	ListID       string                     `json:"list_id"`
	ListName     string                     `json:"list_name"`
	Status       string                     `json:"status"`
	Due          string                     `json:"due,omitempty"`
	DueComplete  bool                       `json:"due_complete"`
	URL          string                     `json:"url,omitempty"`
	Attachments  []trelloHomeworkAttachment `json:"attachments"`
	Error        string                     `json:"error,omitempty"`
}

type trelloHomeworkReport struct {
	From    string               `json:"from"`
	To      string               `json:"to"`
	Date    string               `json:"date"`
	BoardID string               `json:"board_id"`
	Dir     string               `json:"dir"`
	Cards   []trelloHomeworkCard `json:"cards"`
}

// The list is authoritative; completion flags alone cannot distinguish corrections.
func trelloHomeworkStatus(listName string) string {
	switch listName {
	case "待完成":
		return "todo"
	case "已完成":
		return "completed"
	case "待改错":
		return "needs_correction"
	case "已改错":
		return "corrected"
	default:
		return "unknown"
	}
}

func newTrelloHomeworkCommand() *cobra.Command {
	var boardID, day, from, to, dir, subject string
	var includeActions, audioOnly, transcript, withASR bool
	var maxBytes int64
	var maxWidth int
	cmd := &cobra.Command{Use: "homework", Short: "Batch homework report by due date with attachments downloaded", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		filterSubject, err := normalizeHomeworkSubject(subject)
		if err != nil {
			return err
		}
		start, end, err := homeworkDateRange(day, from, to, time.Now())
		if err != nil {
			return err
		}
		date := start.Format(time.DateOnly)
		lastDate := end.AddDate(0, 0, -1).Format(time.DateOnly)
		if from != "" {
			date += "_" + lastDate
		}
		if dir == "" {
			dir = "homework-" + date
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		selectedBoardID := boardID
		if selectedBoardID == "" {
			selectedBoardID = client.BoardID
		}
		if selectedBoardID == "" {
			return fmt.Errorf("--board is required unless your Microsoft account has a saved CNote homework board")
		}
		// 单个请求设超时，避免不稳定链路把整个命令挂死；失败由 trelloWithRetry 重试。
		client.HTTPClient = &http.Client{Timeout: 60 * time.Second}
		ctx := cmd.Context()

		listsData, err := trelloWithRetry(ctx, func(ctx context.Context) ([]byte, error) {
			return client.Lists(ctx, selectedBoardID)
		})
		if err != nil {
			return err
		}
		var lists []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(listsData, &lists); err != nil {
			return err
		}
		listNames := make(map[string]string, len(lists))
		for _, list := range lists {
			listNames[list.ID] = list.Name
		}

		cardsData, err := trelloWithRetry(ctx, func(ctx context.Context) ([]byte, error) {
			return client.BoardCards(ctx, selectedBoardID)
		})
		if err != nil {
			return err
		}
		cardsData, err = filterCardsDueBetween(cardsData, start, end)
		if err != nil {
			return err
		}
		var cards []struct {
			Description string `json:"desc"`
			ID          string `json:"id"`
			Name        string `json:"name"`
			Due         string `json:"due"`
			DueComplete bool   `json:"dueComplete"`
			IDList      string `json:"idList"`
			URL         string `json:"url"`
		}
		if err := json.Unmarshal(cardsData, &cards); err != nil {
			return err
		}

		report := trelloHomeworkReport{From: start.Format(time.DateOnly), To: lastDate, Date: date, BoardID: selectedBoardID, Dir: dir, Cards: make([]trelloHomeworkCard, 0, len(cards))}
		for _, card := range cards {
			cardSubject := parseHomeworkSubject(card.Description)
			if filterSubject != "" && cardSubject != filterSubject {
				continue
			}
			transcribe := transcript && isEnglishHomeworkCard(card.Name, card.Description)
			// An explicit --asr overrides the legacy English-only default,
			// including --asr=false to skip ASR for every homework type.
			if cmd.Flags().Changed("asr") {
				transcribe = withASR
			}
			entry := trelloHomeworkCard{
				Description: card.Description,
				ID:          card.ID,
				Name:        card.Name,
				Subject:     cardSubject,
				ListID:      card.IDList,
				ListName:    listNames[card.IDList],
				Due:         card.Due,
				DueComplete: card.DueComplete,
				URL:         card.URL,
				Attachments: make([]trelloHomeworkAttachment, 0),
			}
			if entry.ListName == "" {
				entry.ListName = card.IDList
			}
			entry.Status = trelloHomeworkStatus(entry.ListName)
			if includeActions {
				data, err := trelloWithRetry(ctx, func(ctx context.Context) ([]byte, error) {
					return client.Actions(ctx, card.ID, 1000)
				})
				if err != nil {
					entry.ActionsError = err.Error()
				} else if !json.Valid(data) {
					entry.ActionsError = "invalid actions JSON"
				} else {
					entry.Actions = json.RawMessage(data)
				}
			}
			attachmentsData, err := trelloWithRetry(ctx, func(ctx context.Context) ([]byte, error) {
				return client.Attachments(ctx, card.ID)
			})
			if err != nil {
				entry.Error = fmt.Sprintf("list attachments: %v", err)
				report.Cards = append(report.Cards, entry)
				continue
			}
			var attachments []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				MIMEType string `json:"mimeType"`
				URL      string `json:"url"`
			}
			if err := json.Unmarshal(attachmentsData, &attachments); err != nil {
				entry.Error = fmt.Sprintf("parse attachments: %v", err)
				report.Cards = append(report.Cards, entry)
				continue
			}
			for _, attachment := range attachments {
				if audioOnly && !strings.HasPrefix(attachment.Name, "homework-audio-") {
					continue
				}
				item := trelloHomeworkAttachment{ID: attachment.ID, Name: attachment.Name, MIMEType: attachment.MIMEType, HomeworkPhotoURL: attachment.URL}
				download, err := trelloWithRetry(ctx, func(ctx context.Context) (trello.AttachmentDownload, error) {
					return client.DownloadAttachmentSized(ctx, card.ID, attachment.ID, maxWidth, maxBytes)
				})
				if err != nil {
					item.Error = err.Error()
					entry.Attachments = append(entry.Attachments, item)
					continue
				}
				if download.MIMEType != "" {
					item.MIMEType = download.MIMEType
				}
				cardDir := filepath.Join(dir, sanitizeTrelloFilename(card.ID+"-"+card.Name))
				if err := os.MkdirAll(cardDir, 0755); err != nil {
					item.Error = err.Error()
					entry.Attachments = append(entry.Attachments, item)
					continue
				}
				filename := sanitizeTrelloFilename(download.Name)
				savedTo := filepath.Join(cardDir, filename)
				if _, err := os.Stat(savedTo); err == nil {
					savedTo = filepath.Join(cardDir, sanitizeTrelloFilename(download.ID+"-"+download.Name))
				}
				if err := output.WriteFile(savedTo, download.Data); err != nil {
					item.Error = err.Error()
				} else {
					item.SavedTo = savedTo
					item.SizeBytes = len(download.Data)
					if transcribe && isHomeworkAudio(item.Name, item.MIMEType) {
						transcribeHomeworkAudio(ctx, &item, download.Data)
					}
				}
				entry.Attachments = append(entry.Attachments, item)
			}
			report.Cards = append(report.Cards, entry)
		}
		if pretty, _ := cmd.Flags().GetBool("pretty"); pretty {
			_, err := fmt.Fprint(cmd.OutOrStdout(), formatTrelloHomeworkReport(report))
			return err
		}
		body, err := json.Marshal(report)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, body)
	}}
	cmd.Flags().StringVar(&boardID, "board", "", "board ID (defaults to the board saved in CNote)")
	cmd.Flags().StringVar(&day, "date", "", "local date in YYYY-MM-DD; defaults to today")
	cmd.Flags().StringVar(&from, "from", "", "first local due date, YYYY-MM-DD (requires --to)")
	cmd.Flags().StringVar(&to, "to", "", "last local due date, inclusive (requires --from)")
	cmd.Flags().BoolVar(&includeActions, "include-actions", false, "include up to 1000 recent actions per card, including submission comments")
	cmd.Flags().BoolVar(&audioOnly, "audio-only", false, "only include attachments named homework-audio-*")
	cmd.Flags().BoolVar(&transcript, "transcript", true, "automatically transcribe audio on English cards (legacy default; overridden by --asr)")
	cmd.Flags().BoolVar(&withASR, "asr", false, "transcribe audio attachments for all homework types; --asr=false disables all transcription")
	cmd.Flags().StringVar(&dir, "dir", "", "directory to save attachments; defaults to homework-<date>")
	cmd.Flags().StringVar(&subject, "subject", "", "filter cards by homework subject (e.g. chinese, math, english, physics, summary, or Chinese name)")
	cmd.Flags().IntVar(&maxWidth, "max-width", 1200, "download the largest image preview up to this width; 0 downloads the original")
	cmd.Flags().Int64Var(&maxBytes, "max-bytes", 25<<20, "maximum attachment size to download")
	return cmd
}

func homeworkDateRange(day, from, to string, now time.Time) (time.Time, time.Time, error) {
	if from == "" && to == "" {
		return localDayRange(day, now)
	}
	if day != "" || from == "" || to == "" {
		return time.Time{}, time.Time{}, fmt.Errorf("use either --date or both --from and --to")
	}
	start, _, err := localDayRange(from, now)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	last, end, err := localDayRange(to, now)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if last.Before(start) {
		return time.Time{}, time.Time{}, fmt.Errorf("--to must not be before --from")
	}
	return start, end, nil
}

// formatTrelloHomeworkReport 按 --pretty 约定把作业报告渲染成人可读文本。
func formatTrelloHomeworkReport(report trelloHomeworkReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "日期: %s\n目录: %s\n卡片数: %d\n", report.Date, report.Dir, len(report.Cards))
	for _, card := range report.Cards {
		fmt.Fprintf(&b, "\n[%s] %s\n", card.ListName, card.Name)
		if card.Subject != "" {
			fmt.Fprintf(&b, "  学科: %s\n", card.Subject)
		}
		if card.Description != "" {
			fmt.Fprintf(&b, "  作业内容: %s\n", card.Description)
		}
		if card.ActionsError != "" {
			fmt.Fprintf(&b, "  历史读取失败: %s\n", card.ActionsError)
		}
		if len(card.Actions) > 0 {
			fmt.Fprintf(&b, "  提交历史: %s\n", card.Actions)
		}
		if card.Error != "" {
			fmt.Fprintf(&b, "  错误: %s\n", card.Error)
			continue
		}
		if len(card.Attachments) == 0 {
			b.WriteString("  (无附件)\n")
		}
		for _, att := range card.Attachments {
			label := "作业附件"
			if strings.HasPrefix(att.Name, "homework-audio-") {
				label = "作业录音"
			}
			if att.Error != "" {
				fmt.Fprintf(&b, "  %s: %s (下载失败: %s)\n", label, att.Name, att.Error)
				continue
			}
			fmt.Fprintf(&b, "  %s: %s (%d bytes)\n", label, att.Name, att.SizeBytes)
			if att.SavedTo != "" {
				fmt.Fprintf(&b, "    本地: %s\n", att.SavedTo)
			}
			if att.HomeworkPhotoURL != "" {
				fmt.Fprintf(&b, "    链接: %s\n", att.HomeworkPhotoURL)
			}
			if att.Transcript != "" {
				fmt.Fprintf(&b, "    识别文本: %s\n", att.Transcript)
			}
			if att.TranscriptError != "" {
				fmt.Fprintf(&b, "    识别失败: %s\n", att.TranscriptError)
			}
		}
	}
	return b.String()
}

func newTrelloCardCommand(service HomeworkService) *cobra.Command {
	cmd := &cobra.Command{Use: "card", Short: "Create, update, move, and inspect cards"}
	cmd.AddCommand(
		newTrelloGetCardCommand(),
		newTrelloCreateCardCommand(),
		newTrelloUpdateCardCommand(),
		newTrelloMoveCardCommand(),
		newTrelloDeleteCardCommand(),
		newTrelloAttachCardCommand(),
		newTrelloReviewCommand(service),
		newTrelloAttachmentsCommand(),
		newTrelloAttachmentCommand(),
		newTrelloActionsCommand(),
	)
	return cmd
}

func newTrelloGetCardCommand() *cobra.Command {
	return &cobra.Command{Use: "get <card-id>", Short: "Get a card's detail", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Card(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}

func newTrelloDeleteCardCommand() *cobra.Command {
	return &cobra.Command{Use: "delete <card-id>", Short: "Permanently delete a card", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.DeleteCard(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}

func newTrelloCreateCardCommand() *cobra.Command {
	var listID, name, desc, due, labels, taskType, subject, task, link, requirements, readingText, readingFile string
	var words []string
	cmd := &cobra.Command{Use: "create", Short: "Create a task card", RunE: func(cmd *cobra.Command, _ []string) error {
		if listID == "" || name == "" {
			return fmt.Errorf("--list and --name are required")
		}
		if readingFile != "" {
			if readingText != "" {
				return fmt.Errorf("--reading-text and --reading-file are mutually exclusive")
			}
			body, err := os.ReadFile(readingFile)
			if err != nil {
				return err
			}
			readingText = string(body)
			if strings.TrimSpace(readingText) == "" {
				return fmt.Errorf("reading file is empty")
			}
		}
		cardDesc, err := homeworkCardDescriptionWithSubject(taskType, subject, task, desc, link, requirements, words, readingText)
		if err != nil {
			return err
		}
		fields := url.Values{"idList": {listID}, "name": {name}}
		if cardDesc != "" {
			fields.Set("desc", cardDesc)
		}
		if due != "" {
			fields.Set("due", due)
		}
		if labels != "" {
			fields.Set("idLabels", labels)
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.CreateCard(cmd.Context(), fields)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&listID, "list", "", "target list ID")
	cmd.Flags().StringVar(&name, "name", "", "card title")
	cmd.Flags().StringVar(&desc, "desc", "", "card description")
	cmd.Flags().StringVar(&requirements, "requirements", "", "homework instructions shown and read aloud by the tablet")
	cmd.Flags().StringVar(&due, "due", "", "RFC3339 deadline")
	cmd.Flags().StringVar(&labels, "labels", "", "comma-separated label IDs")
	cmd.Flags().StringVar(&taskType, "type", "normal", "homework type: normal, school, course, word_memorization, english_reading, arithmetic, or preview")
	cmd.Flags().StringVar(&subject, "subject", "", "homework subject: chinese, math, english, physics, chemistry, biology, history, geography, politics, science, pe, music, art, it, general_tech, summary, or other")
	cmd.Flags().StringVar(&readingText, "reading-text", "", "English original text for local sentence reading")
	cmd.Flags().StringVar(&readingFile, "reading-file", "", "UTF-8 file containing the English original text")
	cmd.Flags().StringVar(&task, "task", "", "type-specific content, such as words, an English-reading link, arithmetic questions, or optional preview requirements")
	cmd.Flags().StringArrayVar(&words, "word", nil, "one word or phrase; repeat for word memorization or before an English reading assignment")
	cmd.Flags().StringVar(&link, "link", "", "optional homework link for normal, school, or course (requires --task)")
	return cmd
}

const homeworkSubjectFieldName = "学科"

// normalizeHomeworkSubject normalizes a K-12 (elementary through high school)
// homework subject (plus summary and other) into its canonical Chinese name.
// An empty value returns "" without error.
func normalizeHomeworkSubject(value string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(value))
	if key == "" {
		return "", nil
	}
	switch key {
	case "chinese", "语文":
		return "语文", nil
	case "math", "mathematics", "数学":
		return "数学", nil
	case "english", "英语":
		return "英语", nil
	case "physics", "物理":
		return "物理", nil
	case "chemistry", "化学":
		return "化学", nil
	case "biology", "生物":
		return "生物", nil
	case "history", "历史":
		return "历史", nil
	case "geography", "地理":
		return "地理", nil
	case "politics", "政治", "道法", "道德与法治", "思想政治":
		return "政治", nil
	case "science", "科学":
		return "科学", nil
	case "pe", "sports", "体育", "体育与健康":
		return "体育", nil
	case "music", "音乐":
		return "音乐", nil
	case "art", "美术":
		return "美术", nil
	case "it", "info_tech", "info-tech", "information_technology", "information-technology", "信息技术", "信息科技":
		return "信息技术", nil
	case "general_tech", "general-tech", "通用技术":
		return "通用技术", nil
	case "summary", "总结":
		return "总结", nil
	case "other", "其他", "其它":
		return "其他", nil
	default:
		return "", fmt.Errorf("unsupported homework subject %q; use chinese, math, english, physics, chemistry, biology, history, geography, politics, science, pe, music, art, it, general_tech, summary, or other", value)
	}
}

func parseHomeworkSubject(desc string) string {
	for _, line := range strings.FieldsFunc(desc, func(r rune) bool { return r == '\r' || r == '\n' }) {
		trimmed := strings.TrimSpace(line)
		var rest string
		switch {
		case strings.HasPrefix(trimmed, homeworkSubjectFieldName+"："):
			rest = strings.TrimPrefix(trimmed, homeworkSubjectFieldName+"：")
		case strings.HasPrefix(trimmed, homeworkSubjectFieldName+":"):
			rest = strings.TrimPrefix(trimmed, homeworkSubjectFieldName+":")
		default:
			continue
		}
		rest = strings.TrimSpace(rest)
		if normalized, err := normalizeHomeworkSubject(rest); err == nil && normalized != "" {
			return normalized
		}
		if rest != "" {
			return rest
		}
	}
	return ""
}

// homeworkCardDescription translates structured homework types into
// plain Trello card text. Every card always gets a type line, defaulting to
// 普通作业 when --type is omitted or empty.
func homeworkCardDescription(taskType, task, desc, link, requirements string, orderedWords []string, readingTexts ...string) (string, error) {
	return homeworkCardDescriptionWithSubject(taskType, "", task, desc, link, requirements, orderedWords, readingTexts...)
}

func homeworkCardDescriptionWithSubject(taskType, subject, task, desc, link, requirements string, orderedWords []string, readingTexts ...string) (string, error) {
	subjectName, err := normalizeHomeworkSubject(subject)
	if err != nil {
		return "", err
	}
	if subjectName != "" {
		desc = appendHomeworkDescription(desc, homeworkSubjectFieldName+"："+subjectName)
	}
	readingText := ""
	if len(readingTexts) > 0 {
		readingText = strings.TrimSpace(strings.ReplaceAll(readingTexts[0], "\r\n", "\n"))
	}
	if readingText != "" && taskType != "english_reading" && taskType != "english-reading" && taskType != "阅读英语" {
		return "", fmt.Errorf("reading text is only supported for English reading")
	}
	var instructions []string
	for _, line := range strings.FieldsFunc(requirements, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if line = strings.TrimSpace(line); line != "" {
			instructions = append(instructions, line)
		}
	}
	if len(instructions) > 0 {
		desc = appendHomeworkDescription(desc, "作业要求："+strings.Join(instructions, "\n"))
	}

	taskType = strings.ToLower(strings.TrimSpace(taskType))
	isWordTask := taskType == "word_memorization" || taskType == "word-memorization" || taskType == "背单词"
	isReadingTask := taskType == "english_reading" || taskType == "english-reading" || taskType == "阅读英语"
	if len(orderedWords) > 0 {
		if !isWordTask && !isReadingTask {
			return "", fmt.Errorf("--word is only supported for word memorization or English reading")
		}
		if isWordTask && strings.TrimSpace(task) != "" {
			return "", fmt.Errorf("--word cannot be combined with --task for word memorization")
		}
		orderedWords = append([]string(nil), orderedWords...)
		for i, entry := range orderedWords {
			word := strings.TrimSpace(entry)
			if word == "" || strings.ContainsAny(word, ",，\r\n") {
				return "", fmt.Errorf("each --word must contain exactly one word or phrase")
			}
			normalized, err := normalizeHomeworkWord(word)
			if err != nil {
				return "", fmt.Errorf("invalid --word: %w", err)
			}
			orderedWords[i] = normalized
		}
	}
	link = strings.TrimSpace(link)
	isGeneralTask := taskType == "" || taskType == "normal" || taskType == "普通作业" || taskType == "school" || taskType == "学校作业" || taskType == "course" || taskType == "课程"
	if link != "" {
		if !isGeneralTask {
			return "", fmt.Errorf("--link is only supported for normal, school, and course homework")
		}
		if strings.ContainsAny(link, "\r\n") {
			return "", fmt.Errorf("--link must be a single link without line breaks")
		}
	}
	switch taskType {
	case "", "normal", "普通作业", "school", "学校作业", "course", "课程":
		content := strings.TrimSpace(task)
		if content == "" && link != "" {
			return "", fmt.Errorf("--task must contain homework content when --link is provided")
		}
		typeName := "普通作业"
		if taskType == "school" || taskType == "学校作业" {
			typeName = "学校作业"
		} else if taskType == "course" || taskType == "课程" {
			typeName = "课程"
		}
		generated := "类型: " + typeName
		if content != "" {
			generated += "\n作业内容: " + content
		}
		if link != "" {
			generated += fmt.Sprintf("\n作业链接: [%s](%s)", link, link)
		}
		return appendHomeworkDescription(desc, generated), nil
	case "word_memorization", "word-memorization", "背单词":
		words := orderedWords
		if len(words) == 0 {
			var err error
			words, err = normalizeHomeworkWords(task)
			if err != nil {
				return "", fmt.Errorf("invalid --task word list: %w", err)
			}
		}
		if len(words) == 0 {
			return "", fmt.Errorf("--task must contain at least one word when --type is word_memorization")
		}
		generated := "作业类型：背单词\n背单词：" + strings.Join(words, ", ")
		return appendHomeworkDescription(desc, generated), nil
	case "arithmetic", "口算":
		questions := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(task, "\r\n", "\n"), "\r", "\n"))
		if questions == "" {
			return "", fmt.Errorf("--task must contain arithmetic questions, one per line, when --type is arithmetic")
		}
		return appendHomeworkDescription(desc, "作业类型：口算\n作业内容：\n"+questions), nil
	case "preview", "预习":
		generated := "作业类型：预习\n预习要求："
		if requirements := strings.TrimSpace(task); requirements != "" {
			generated += "\n" + requirements
		}
		return appendHomeworkDescription(desc, generated), nil
	case "english_reading", "english-reading", "阅读英语":
		link := strings.TrimSpace(task)
		if link == "" && readingText == "" {
			return "", fmt.Errorf("provide --reading-text, --reading-file, or a reading link in --task")
		}
		generated := "作业类型：阅读英语"
		if link != "" {
			generated += "\n阅读英语链接：" + link
		}
		if len(orderedWords) > 0 {
			generated += "\n读单词：" + strings.Join(orderedWords, ", ")
		}
		if readingText != "" {
			generated += "\n\n英语原文：\n" + readingText
		}
		result := appendHomeworkDescription(desc, generated)
		if len(utf16.Encode([]rune(result))) > 16384 {
			return "", fmt.Errorf("card description exceeds Trello's 16384-character limit")
		}
		return result, nil
	default:
		return "", fmt.Errorf("unsupported homework type %q; use normal, school, course, word_memorization, english_reading, arithmetic, or preview", taskType)
	}
}

// Keep these rules aligned with HomeworkTaskDetails.words in the Android app.
var homeworkVocabulary = regexp.MustCompile(`^[A-Za-z]+(?:['’-][A-Za-z]+)*(?: +[A-Za-z]+(?:['’-][A-Za-z]+)*)*$`)
var homeworkVocabularyAnnotation = regexp.MustCompile(`\(([^()]*)\)|（([^（）]*)）`)
var homeworkChineseAnnotation = regexp.MustCompile(`^[\p{Han}\s、，。；：]+$`)

func normalizeHomeworkWord(value string) (string, error) {
	expanded := homeworkVocabularyAnnotation.ReplaceAllStringFunc(value, func(annotation string) string {
		parts := homeworkVocabularyAnnotation.FindStringSubmatch(annotation)
		content := strings.TrimSpace(parts[1] + parts[2])
		switch {
		case homeworkVocabulary.MatchString(content):
			return " " + content + " "
		case homeworkChineseAnnotation.MatchString(content):
			return ""
		default:
			return annotation
		}
	})
	word := strings.Join(strings.Fields(expanded), " ")
	if !homeworkVocabulary.MatchString(word) {
		return "", fmt.Errorf("%q is not a supported English word or phrase; use English letters, apostrophes, hyphens and spaces", value)
	}
	return word, nil
}

func normalizeHomeworkWords(task string) ([]string, error) {
	var words []string
	for _, entry := range strings.FieldsFunc(task, func(r rune) bool { return r == ',' || r == '，' }) {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		word, err := normalizeHomeworkWord(entry)
		if err != nil {
			return nil, err
		}
		words = append(words, word)
	}
	return words, nil
}

func appendHomeworkDescription(desc, generated string) string {
	if strings.TrimSpace(desc) == "" {
		return generated
	}
	return desc + "\n\n" + generated
}

func newTrelloUpdateCardCommand() *cobra.Command {
	var name, desc, due, descFile string
	var complete bool
	cmd := &cobra.Command{Use: "update <card-id>", Short: "Update a card", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("desc-file") {
			if cmd.Flags().Changed("desc") {
				return fmt.Errorf("--desc and --desc-file are mutually exclusive")
			}
			body, err := os.ReadFile(descFile)
			if err != nil {
				return err
			}
			desc = string(body)
		}
		if len(utf16.Encode([]rune(desc))) > 16384 {
			return fmt.Errorf("card description exceeds Trello's 16384-character limit")
		}
		fields := url.Values{}
		for _, field := range []struct{ name, value string }{{"name", name}, {"desc", desc}, {"due", due}} {
			if cmd.Flags().Changed(field.name) || field.name == "desc" && cmd.Flags().Changed("desc-file") {
				fields.Set(field.name, field.value)
			}
		}
		if cmd.Flags().Changed("complete") {
			fields.Set("dueComplete", strconv.FormatBool(complete))
		}
		if len(fields) == 0 {
			return fmt.Errorf("provide at least one field to update")
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.UpdateCard(cmd.Context(), args[0], fields)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&descFile, "desc-file", "", "UTF-8 file containing the complete replacement description")
	cmd.Flags().StringVar(&name, "name", "", "new title")
	cmd.Flags().StringVar(&desc, "desc", "", "new description")
	cmd.Flags().StringVar(&due, "due", "", "RFC3339 deadline; empty clears it")
	cmd.Flags().BoolVar(&complete, "complete", false, "mark due date complete or incomplete")
	return cmd
}

func newTrelloMoveCardCommand() *cobra.Command {
	var listID string
	cmd := &cobra.Command{Use: "move <card-id>", Short: "Move a card to a status list", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if listID == "" {
			return fmt.Errorf("--list is required")
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.UpdateCard(cmd.Context(), args[0], url.Values{"idList": {listID}})
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&listID, "list", "", "destination list ID")
	return cmd
}

func newTrelloAttachCardCommand() *cobra.Command {
	var file, name string
	cmd := &cobra.Command{Use: "attach <card-id>", Short: "Upload a result photo or file", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if file == "" {
			return fmt.Errorf("--file is required")
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.AttachFile(cmd.Context(), args[0], file, name)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&file, "file", "", "local file path")
	cmd.Flags().StringVar(&name, "name", "", "attachment display name")
	return cmd
}

func newTrelloAttachmentsCommand() *cobra.Command {
	return &cobra.Command{Use: "attachments <card-id>", Short: "List a card's attachments", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Attachments(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}

func newTrelloAttachmentCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "attachment", Short: "Read an attachment's content"}
	cmd.AddCommand(newTrelloGetAttachmentContentCommand())
	return cmd
}

func newTrelloGetAttachmentContentCommand() *cobra.Command {
	var maxBytes int64
	var maxWidth int
	var outFile string
	cmd := &cobra.Command{Use: "get <card-id> <attachment-id>", Short: "Download an attachment", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		item, err := client.DownloadAttachmentSized(cmd.Context(), args[0], args[1], maxWidth, maxBytes)
		if err != nil {
			return err
		}
		body, err := formatTrelloAttachment(item, outFile)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, body)
	}}
	cmd.Flags().IntVar(&maxWidth, "max-width", 0, "download the largest image preview up to this width (WebP, much smaller); 0 downloads the original")
	cmd.Flags().Int64Var(&maxBytes, "max-bytes", 25<<20, "maximum attachment size to return")
	cmd.Flags().StringVarP(&outFile, "out", "o", "", "save attachment bytes directly to this file")
	return cmd
}

func formatTrelloAttachment(item trello.AttachmentDownload, outFile string) ([]byte, error) {
	result := map[string]interface{}{
		"id":           item.ID,
		"name":         item.Name,
		"mime_type":    item.MIMEType,
		"content_type": item.ContentType,
		"size_bytes":   len(item.Data),
	}
	if outFile != "" {
		if err := output.WriteFile(outFile, item.Data); err != nil {
			return nil, err
		}
		result["saved_to"] = outFile
	} else {
		result["base64"] = base64.StdEncoding.EncodeToString(item.Data)
	}
	return json.Marshal(result)
}

func newTrelloActionsCommand() *cobra.Command {
	var limit int
	cmd := &cobra.Command{Use: "actions <card-id>", Short: "List card history", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Actions(cmd.Context(), args[0], limit)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum actions")
	return cmd
}

func newTrelloWebhookCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "webhook", Short: "Manage Trello webhooks"}
	var callbackURL, modelID, description string
	create := &cobra.Command{Use: "create", Short: "Register a webhook", RunE: func(cmd *cobra.Command, _ []string) error {
		if callbackURL == "" || modelID == "" {
			return fmt.Errorf("--callback-url and --model-id are required")
		}
		fields := url.Values{"callbackURL": {callbackURL}, "idModel": {modelID}}
		if description != "" {
			fields.Set("description", description)
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.CreateWebhook(cmd.Context(), fields)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	create.Flags().StringVar(&callbackURL, "callback-url", "", "public HTTPS callback URL")
	create.Flags().StringVar(&modelID, "model-id", "", "board, list, card, or member ID to watch")
	create.Flags().StringVar(&description, "description", "", "webhook description")
	deleteCmd := &cobra.Command{Use: "delete <webhook-id>", Short: "Delete a webhook", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.DeleteWebhook(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.AddCommand(create, deleteCmd)
	return cmd
}

// ---------- Board CRUD ----------

func newTrelloBoardCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "board", Short: "Get, create, update, and delete boards"}
	cmd.AddCommand(newTrelloGetBoardCommand(), newTrelloCreateBoardCommand(), newTrelloUpdateBoardCommand(), newTrelloDeleteBoardCommand())
	return cmd
}

func newTrelloGetBoardCommand() *cobra.Command {
	return &cobra.Command{Use: "get <board-id>", Short: "Get a board's detail", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.Board(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}

func newTrelloCreateBoardCommand() *cobra.Command {
	var name, desc, orgID string
	var defaultLists bool
	cmd := &cobra.Command{Use: "create", Short: "Create a new board", RunE: func(cmd *cobra.Command, _ []string) error {
		if name == "" {
			return fmt.Errorf("--name is required")
		}
		fields := url.Values{"name": {name}}
		if desc != "" {
			fields.Set("desc", desc)
		}
		if orgID != "" {
			fields.Set("idOrganization", orgID)
		}
		// Trello 默认会创建 To Do / Doing / Done 三个 List；通过 defaultLists=false 可禁用。
		if cmd.Flags().Changed("default-lists") {
			fields.Set("defaultLists", strconv.FormatBool(defaultLists))
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.CreateBoard(cmd.Context(), fields)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&name, "name", "", "board name")
	cmd.Flags().StringVar(&desc, "desc", "", "board description")
	cmd.Flags().StringVar(&orgID, "org", "", "workspace (organization) ID")
	cmd.Flags().BoolVar(&defaultLists, "default-lists", true, "create the default To Do/Doing/Done lists")
	return cmd
}

func newTrelloUpdateBoardCommand() *cobra.Command {
	var name, desc string
	var closed bool
	cmd := &cobra.Command{Use: "update <board-id>", Short: "Update a board", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		fields := url.Values{}
		if cmd.Flags().Changed("name") {
			fields.Set("name", name)
		}
		if cmd.Flags().Changed("desc") {
			fields.Set("desc", desc)
		}
		if cmd.Flags().Changed("closed") {
			fields.Set("closed", strconv.FormatBool(closed))
		}
		if len(fields) == 0 {
			return fmt.Errorf("provide at least one field to update")
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.UpdateBoard(cmd.Context(), args[0], fields)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringVar(&desc, "desc", "", "new description")
	cmd.Flags().BoolVar(&closed, "closed", false, "archive (true) or reopen (false) the board")
	return cmd
}

func newTrelloDeleteBoardCommand() *cobra.Command {
	return &cobra.Command{Use: "delete <board-id>", Short: "Permanently delete a board", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.DeleteBoard(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}

// ---------- List CRUD ----------

func newTrelloListCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "list", Short: "Get, create, update, and archive lists"}
	cmd.AddCommand(newTrelloGetListCommand(), newTrelloCreateListCommand(), newTrelloUpdateListCommand(), newTrelloArchiveListCommand())
	return cmd
}

func newTrelloGetListCommand() *cobra.Command {
	return &cobra.Command{Use: "get <list-id>", Short: "Get a list's detail", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.List(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}

func newTrelloCreateListCommand() *cobra.Command {
	var boardID, name, pos string
	cmd := &cobra.Command{Use: "create", Short: "Create a new list on a board", RunE: func(cmd *cobra.Command, _ []string) error {
		if boardID == "" || name == "" {
			return fmt.Errorf("--board and --name are required")
		}
		fields := url.Values{"idBoard": {boardID}, "name": {name}}
		if pos != "" {
			fields.Set("pos", pos)
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.CreateList(cmd.Context(), fields)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&boardID, "board", "", "target board ID")
	cmd.Flags().StringVar(&name, "name", "", "list name")
	cmd.Flags().StringVar(&pos, "pos", "", "position: top, bottom, or numeric")
	return cmd
}

func newTrelloUpdateListCommand() *cobra.Command {
	var name, pos, boardID string
	var closed bool
	cmd := &cobra.Command{Use: "update <list-id>", Short: "Update a list", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		fields := url.Values{}
		if cmd.Flags().Changed("name") {
			fields.Set("name", name)
		}
		if cmd.Flags().Changed("pos") {
			fields.Set("pos", pos)
		}
		if cmd.Flags().Changed("board") {
			fields.Set("idBoard", boardID)
		}
		if cmd.Flags().Changed("closed") {
			fields.Set("closed", strconv.FormatBool(closed))
		}
		if len(fields) == 0 {
			return fmt.Errorf("provide at least one field to update")
		}
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.UpdateList(cmd.Context(), args[0], fields)
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringVar(&pos, "pos", "", "new position: top, bottom, or numeric")
	cmd.Flags().StringVar(&boardID, "board", "", "move to a different board")
	cmd.Flags().BoolVar(&closed, "closed", false, "archive (true) or reopen (false) the list")
	return cmd
}

func newTrelloArchiveListCommand() *cobra.Command {
	// Trello REST 不提供 List 的真删除，这里以归档代替；如需恢复，用 `list update --closed=false`。
	return &cobra.Command{Use: "archive <list-id>", Short: "Archive a list (Trello has no hard delete for lists)", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := getTrelloClient(cmd.Context())
		if err != nil {
			return err
		}
		data, err := client.ArchiveList(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeTrelloJSON(cmd, data)
	}}
}
