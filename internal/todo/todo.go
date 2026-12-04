package todo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const graphBase = "https://graph.microsoft.com/v1.0"

// ErrAuthRequired indicates the Microsoft OAuth token lacks Tasks.ReadWrite consent.
var ErrAuthRequired = errors.New("Microsoft To Do 权限不足，请运行 `cyeam login` 重新登录授权")

type Client struct {
	httpClient *http.Client
	tokenFunc  func(ctx context.Context) (string, error)
	baseURL    string
}

func NewClient(tokenFunc func(ctx context.Context) (string, error)) *Client {
	return &Client{
		httpClient: http.DefaultClient,
		tokenFunc:  tokenFunc,
		baseURL:    graphBase,
	}
}

func NewClientWithBase(baseURL string, httpClient *http.Client, tokenFunc func(ctx context.Context) (string, error)) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	if baseURL == "" {
		baseURL = graphBase
	}
	return &Client{
		httpClient: httpClient,
		tokenFunc:  tokenFunc,
		baseURL:    strings.TrimRight(baseURL, "/"),
	}
}

type TaskList struct {
	ID                string `json:"id"`
	DisplayName       string `json:"displayName"`
	WellknownListName string `json:"wellknownListName,omitempty"`
	IsOwner           bool   `json:"isOwner,omitempty"`
}

type DateTimeTimeZone struct {
	DateTime string `json:"dateTime"`
	TimeZone string `json:"timeZone"`
}

type ItemBody struct {
	Content     string `json:"content"`
	ContentType string `json:"contentType"`
}

type RecurrencePattern struct {
	Type           string   `json:"type"`
	Interval       int      `json:"interval"`
	DaysOfWeek     []string `json:"daysOfWeek,omitempty"`
	DayOfMonth     int      `json:"dayOfMonth,omitempty"`
	Month          int      `json:"month,omitempty"`
	FirstDayOfWeek string   `json:"firstDayOfWeek,omitempty"`
}

type RecurrenceRange struct {
	Type      string `json:"type"`
	StartDate string `json:"startDate"`
}

type PatternedRecurrence struct {
	Pattern RecurrencePattern `json:"pattern"`
	Range   RecurrenceRange   `json:"range"`
}

type Task struct {
	ID                   string               `json:"id"`
	Title                string               `json:"title"`
	Body                 *ItemBody            `json:"body,omitempty"`
	Status               string               `json:"status"`
	Importance           string               `json:"importance,omitempty"`
	IsReminderOn         bool                 `json:"isReminderOn"`
	ReminderDateTime     *DateTimeTimeZone    `json:"reminderDateTime,omitempty"`
	DueDateTime          *DateTimeTimeZone    `json:"dueDateTime,omitempty"`
	Recurrence           *PatternedRecurrence `json:"recurrence,omitempty"`
	CreatedDateTime      string               `json:"createdDateTime,omitempty"`
	LastModifiedDateTime string               `json:"lastModifiedDateTime,omitempty"`
}

type CreateInput struct {
	Title      string
	Notes      string
	Importance string
	RemindAt   *time.Time
	DueAt      *time.Time
	Recurrence *PatternedRecurrence
}

type UpdateInput struct {
	Title           *string
	Notes           *string
	Status          *string
	Importance      *string
	RemindAt        *time.Time
	ClearReminder   bool
	DueAt           *time.Time
	ClearDue        bool
	Recurrence      *PatternedRecurrence
	ClearRecurrence bool
}

func (c *Client) do(ctx context.Context, method, fullURL string, body any, preferUTC bool) ([]byte, error) {
	token, err := c.tokenFunc(ctx)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if preferUTC {
		req.Header.Set("Prefer", `outlook.timezone="UTC"`)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, ErrAuthRequired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("microsoft to do API error %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	return io.ReadAll(resp.Body)
}

func (c *Client) ListLists(ctx context.Context) ([]TaskList, error) {
	data, err := c.do(ctx, http.MethodGet, c.baseURL+"/me/todo/lists?$top=50", nil, false)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Value []TaskList `json:"value"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}
	return resp.Value, nil
}

func (c *Client) ResolveListID(ctx context.Context, listRef string) (string, error) {
	lists, err := c.ListLists(ctx)
	if err != nil {
		return "", err
	}
	if len(lists) == 0 {
		return "", errors.New("当前微软账号没有可用的 To Do 任务列表")
	}
	ref := strings.TrimSpace(listRef)
	if ref == "" {
		for _, l := range lists {
			if l.WellknownListName == "defaultList" {
				return l.ID, nil
			}
		}
		return lists[0].ID, nil
	}
	for _, l := range lists {
		if l.ID == ref || strings.EqualFold(l.DisplayName, ref) {
			return l.ID, nil
		}
	}
	return "", fmt.Errorf("找不到名为 %q 的 To Do 列表", ref)
}

type ListOptions struct {
	IncludeCompleted bool
	Status           string // "active" | "completed" | "all"
	From             *time.Time
	To               *time.Time
}

func buildListFilter(opts ListOptions, includeReminderOr bool) string {
	var parts []string
	switch strings.ToLower(strings.TrimSpace(opts.Status)) {
	case "completed":
		parts = append(parts, "status eq 'completed'")
	case "all":
		// no status filter
	default:
		if !opts.IncludeCompleted {
			parts = append(parts, "status ne 'completed'")
		}
	}
	if opts.From != nil || opts.To != nil {
		var dueConds, remConds []string
		if opts.From != nil {
			s := opts.From.UTC().Format("2006-01-02T15:04:05")
			dueConds = append(dueConds, fmt.Sprintf("dueDateTime/dateTime ge '%s'", s))
			remConds = append(remConds, fmt.Sprintf("reminderDateTime/dateTime ge '%s'", s))
		}
		if opts.To != nil {
			s := opts.To.UTC().Format("2006-01-02T15:04:05")
			dueConds = append(dueConds, fmt.Sprintf("dueDateTime/dateTime lt '%s'", s))
			remConds = append(remConds, fmt.Sprintf("reminderDateTime/dateTime lt '%s'", s))
		}
		dueExpr := strings.Join(dueConds, " and ")
		if includeReminderOr {
			remExpr := strings.Join(remConds, " and ")
			parts = append(parts, fmt.Sprintf("((%s) or (%s))", dueExpr, remExpr))
		} else {
			parts = append(parts, fmt.Sprintf("(%s)", dueExpr))
		}
	}
	return strings.Join(parts, " and ")
}

func parseGraphUTC(dt *DateTimeTimeZone) (time.Time, bool) {
	if dt == nil || strings.TrimSpace(dt.DateTime) == "" {
		return time.Time{}, false
	}
	raw := strings.TrimSpace(dt.DateTime)
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), true
	}
	trimmed := strings.SplitN(raw, ".", 2)[0]
	if t, err := time.Parse("2006-01-02T15:04:05", trimmed); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func taskInWindow(t Task, from, to *time.Time) bool {
	if from == nil && to == nil {
		return true
	}
	check := func(dt *DateTimeTimeZone) bool {
		ts, ok := parseGraphUTC(dt)
		if !ok {
			return false
		}
		if from != nil && ts.Before(from.UTC()) {
			return false
		}
		if to != nil && !ts.Before(to.UTC()) {
			return false
		}
		return true
	}
	return check(t.DueDateTime) || check(t.ReminderDateTime)
}

func (c *Client) ListTasks(ctx context.Context, listID string, opts ListOptions) ([]Task, error) {
	hasWindow := opts.From != nil || opts.To != nil
	tasks, err := c.fetchTasksWithFilter(ctx, listID, buildListFilter(opts, hasWindow))
	if err != nil && hasWindow && strings.Contains(err.Error(), "API error 400") {
		// Some personal To Do tenants reject OR filters on reminderDateTime; fall back to status-only server filter + client date window.
		fallbackOpts := ListOptions{IncludeCompleted: opts.IncludeCompleted, Status: opts.Status}
		tasks, err = c.fetchTasksWithFilter(ctx, listID, buildListFilter(fallbackOpts, false))
	}
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(tasks))
	for _, t := range tasks {
		if !opts.IncludeCompleted && strings.ToLower(opts.Status) != "completed" && strings.ToLower(opts.Status) != "all" && t.Status == "completed" {
			continue
		}
		if !taskInWindow(t, opts.From, opts.To) {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (c *Client) fetchTasksWithFilter(ctx context.Context, listID, filter string) ([]Task, error) {
	q := url.Values{}
	q.Set("$top", "100")
	if filter != "" {
		q.Set("$filter", filter)
	}
	nextURL := c.baseURL + "/me/todo/lists/" + url.PathEscape(listID) + "/tasks?" + q.Encode()
	var all []Task
	for nextURL != "" {
		data, err := c.do(ctx, http.MethodGet, nextURL, nil, true)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Value    []Task `json:"value"`
			NextLink string `json:"@odata.nextLink"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Value...)
		if resp.NextLink != "" {
			if !strings.HasPrefix(resp.NextLink, c.baseURL+"/") {
				return nil, errors.New("拒绝不可信的 To Do 分页地址")
			}
			nextURL = resp.NextLink
		} else {
			nextURL = ""
		}
	}
	return all, nil
}

func formatUTC(t time.Time) DateTimeTimeZone {
	return DateTimeTimeZone{
		DateTime: t.UTC().Format("2006-01-02T15:04:05.0000000"),
		TimeZone: "UTC",
	}
}

func (c *Client) CreateTask(ctx context.Context, listID string, in CreateInput) (Task, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return Task{}, errors.New("任务标题不能为空")
	}
	payload := map[string]any{
		"title": title,
	}
	if notes := strings.TrimSpace(in.Notes); notes != "" {
		payload["body"] = ItemBody{Content: notes, ContentType: "text"}
	}
	if in.Importance != "" {
		payload["importance"] = in.Importance
	}
	if in.RemindAt != nil {
		payload["isReminderOn"] = true
		payload["reminderDateTime"] = formatUTC(*in.RemindAt)
		if in.DueAt == nil {
			payload["dueDateTime"] = formatUTC(*in.RemindAt)
		}
	}
	if in.DueAt != nil {
		payload["dueDateTime"] = formatUTC(*in.DueAt)
	}
	if in.Recurrence != nil {
		payload["recurrence"] = in.Recurrence
	}
	endpoint := c.baseURL + "/me/todo/lists/" + url.PathEscape(listID) + "/tasks"
	data, err := c.do(ctx, http.MethodPost, endpoint, payload, true)
	if err != nil {
		return Task{}, err
	}
	var created Task
	if err := json.Unmarshal(data, &created); err != nil {
		return Task{}, err
	}
	return created, nil
}

func (c *Client) UpdateTask(ctx context.Context, listID, taskID string, in UpdateInput) (Task, error) {
	if strings.TrimSpace(taskID) == "" {
		return Task{}, errors.New("任务 ID 不能为空")
	}
	payload := map[string]any{}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			return Task{}, errors.New("任务标题不能为空")
		}
		payload["title"] = title
	}
	if in.Notes != nil {
		payload["body"] = ItemBody{Content: strings.TrimSpace(*in.Notes), ContentType: "text"}
	}
	if in.Status != nil {
		payload["status"] = *in.Status
	}
	if in.Importance != nil {
		payload["importance"] = *in.Importance
	}
	if in.ClearReminder {
		payload["isReminderOn"] = false
		payload["reminderDateTime"] = nil
	} else if in.RemindAt != nil {
		payload["isReminderOn"] = true
		payload["reminderDateTime"] = formatUTC(*in.RemindAt)
	}
	if in.ClearDue {
		payload["dueDateTime"] = nil
	} else if in.DueAt != nil {
		payload["dueDateTime"] = formatUTC(*in.DueAt)
	}
	if in.ClearRecurrence {
		payload["recurrence"] = nil
	} else if in.Recurrence != nil {
		payload["recurrence"] = in.Recurrence
	}
	if len(payload) == 0 {
		return Task{}, errors.New("未指定任何要修改的字段")
	}
	endpoint := c.baseURL + "/me/todo/lists/" + url.PathEscape(listID) + "/tasks/" + url.PathEscape(taskID)
	data, err := c.do(ctx, http.MethodPatch, endpoint, payload, true)
	if err != nil {
		return Task{}, err
	}
	var updated Task
	if err := json.Unmarshal(data, &updated); err != nil {
		return Task{}, err
	}
	return updated, nil
}

func (c *Client) DeleteTask(ctx context.Context, listID, taskID string) error {
	if strings.TrimSpace(taskID) == "" {
		return errors.New("任务 ID 不能为空")
	}
	endpoint := c.baseURL + "/me/todo/lists/" + url.PathEscape(listID) + "/tasks/" + url.PathEscape(taskID)
	_, err := c.do(ctx, http.MethodDelete, endpoint, nil, false)
	return err
}
