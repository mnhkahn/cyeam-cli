package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mnhkahn/cyeam-cli/internal/auth"
	"github.com/mnhkahn/cyeam-cli/internal/todo"
	"github.com/spf13/cobra"
)

type TodoClient interface {
	ListLists(ctx context.Context) ([]todo.TaskList, error)
	ResolveListID(ctx context.Context, listRef string) (string, error)
	ListTasks(ctx context.Context, listID string, opts todo.ListOptions) ([]todo.Task, error)
	CreateTask(ctx context.Context, listID string, in todo.CreateInput) (todo.Task, error)
	UpdateTask(ctx context.Context, listID, taskID string, in todo.UpdateInput) (todo.Task, error)
	DeleteTask(ctx context.Context, listID, taskID string) error
}

func todoClient(deps Dependencies) TodoClient {
	if deps.Todo != nil {
		return deps.Todo()
	}
	return todo.NewClient(auth.GetAccessToken)
}

func parseTodoTime(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errors.New("时间不能为空")
	}
	loc := now.Location()
	if strings.HasPrefix(s, "+") {
		if d, err := time.ParseDuration(strings.TrimPrefix(s, "+")); err == nil && d > 0 {
			return now.Add(d), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04",
	} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	if d, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return time.Date(d.Year(), d.Month(), d.Day(), 9, 0, 0, 0, loc), nil
	}
	if hm, err := time.ParseInLocation("15:04", s, loc); err == nil {
		candidate := time.Date(now.Year(), now.Month(), now.Day(), hm.Hour(), hm.Minute(), 0, 0, loc)
		if !candidate.After(now) {
			candidate = candidate.AddDate(0, 0, 1)
		}
		return candidate, nil
	}
	return time.Time{}, fmt.Errorf("无法解析时间 %q（支持 YYYY-MM-DD HH:MM、HH:MM、RFC3339 或 10m/1h）", raw)
}

func parseWeekdays(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	mapping := map[string]string{
		"1": "monday", "mon": "monday", "monday": "monday",
		"2": "tuesday", "tue": "tuesday", "tuesday": "tuesday",
		"3": "wednesday", "wed": "wednesday", "wednesday": "wednesday",
		"4": "thursday", "thu": "thursday", "thursday": "thursday",
		"5": "friday", "fri": "friday", "friday": "friday",
		"6": "saturday", "sat": "saturday", "saturday": "saturday",
		"7": "sunday", "0": "sunday", "sun": "sunday", "sunday": "sunday",
	}
	seen := map[string]bool{}
	var days []string
	for _, part := range strings.Split(raw, ",") {
		key := strings.ToLower(strings.TrimSpace(part))
		if key == "" {
			continue
		}
		day, ok := mapping[key]
		if !ok {
			return nil, fmt.Errorf("无效的星期值 %q（支持 1-7 或 mon..sun）", part)
		}
		if !seen[day] {
			seen[day] = true
			days = append(days, day)
		}
	}
	return days, nil
}

func weekdayName(w time.Weekday) string {
	switch w {
	case time.Monday:
		return "monday"
	case time.Tuesday:
		return "tuesday"
	case time.Wednesday:
		return "wednesday"
	case time.Thursday:
		return "thursday"
	case time.Friday:
		return "friday"
	case time.Saturday:
		return "saturday"
	default:
		return "sunday"
	}
}

func buildRecurrence(repeat string, interval int, weekdaysRaw string, day, month int, anchor time.Time) (*todo.PatternedRecurrence, error) {
	kind := strings.ToLower(strings.TrimSpace(repeat))
	if kind == "" {
		return nil, nil
	}
	if interval < 1 {
		interval = 1
	}
	startDate := anchor.Format("2006-01-02")
	switch kind {
	case "daily":
		return &todo.PatternedRecurrence{
			Pattern: todo.RecurrencePattern{Type: "daily", Interval: interval},
			Range:   todo.RecurrenceRange{Type: "noEnd", StartDate: startDate},
		}, nil
	case "weekly":
		days, err := parseWeekdays(weekdaysRaw)
		if err != nil {
			return nil, err
		}
		if len(days) == 0 {
			days = []string{weekdayName(anchor.Weekday())}
		}
		return &todo.PatternedRecurrence{
			Pattern: todo.RecurrencePattern{
				Type:           "weekly",
				Interval:       interval,
				DaysOfWeek:     days,
				FirstDayOfWeek: "monday",
			},
			Range: todo.RecurrenceRange{Type: "noEnd", StartDate: startDate},
		}, nil
	case "monthly":
		if day <= 0 {
			day = anchor.Day()
		}
		if day < 1 || day > 31 {
			return nil, fmt.Errorf("每月日期必须在 1-31 之间，实际为 %d", day)
		}
		return &todo.PatternedRecurrence{
			Pattern: todo.RecurrencePattern{
				Type:       "absoluteMonthly",
				Interval:   interval,
				DayOfMonth: day,
			},
			Range: todo.RecurrenceRange{Type: "noEnd", StartDate: startDate},
		}, nil
	case "yearly":
		if month <= 0 {
			month = int(anchor.Month())
		}
		if day <= 0 {
			day = anchor.Day()
		}
		if month < 1 || month > 12 || day < 1 || day > 31 {
			return nil, fmt.Errorf("每年月/日无效（月=%d 日=%d）", month, day)
		}
		return &todo.PatternedRecurrence{
			Pattern: todo.RecurrencePattern{
				Type:       "absoluteYearly",
				Interval:   interval,
				Month:      month,
				DayOfMonth: day,
			},
			Range: todo.RecurrenceRange{Type: "noEnd", StartDate: startDate},
		}, nil
	default:
		return nil, fmt.Errorf("不支持的重复类型 %q（支持 daily、weekly、monthly、yearly）", repeat)
	}
}

func validateImportance(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return "", nil
	}
	switch v {
	case "low", "normal", "high":
		return v, nil
	default:
		return "", fmt.Errorf("无效的重要性 %q（支持 low、normal、high）", raw)
	}
}

func validateStatus(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "notStarted", "inProgress", "completed", "waitingOnOthers", "deferred":
		return strings.TrimSpace(raw), nil
	case "todo", "active", "open":
		return "notStarted", nil
	case "done":
		return "completed", nil
	default:
		return "", fmt.Errorf("无效的任务状态 %q（支持 notStarted、inProgress、completed）", raw)
	}
}

func writeJSON(deps Dependencies, v any) error {
	enc := json.NewEncoder(deps.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func parseTodoDateDay(raw string, now time.Time) (time.Time, error) {
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "today", "今天":
		return today, nil
	case "tomorrow", "明天":
		return today.AddDate(0, 0, 1), nil
	case "yesterday", "昨天":
		return today.AddDate(0, 0, -1), nil
	}
	if strings.HasPrefix(s, "+") && strings.HasSuffix(s, "d") {
		n, err := parsePositiveInt(strings.TrimSuffix(strings.TrimPrefix(s, "+"), "d"))
		if err == nil {
			return today.AddDate(0, 0, n), nil
		}
	}
	if d, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return d, nil
	}
	return time.Time{}, fmt.Errorf("无效日期 %q（支持 today、tomorrow、yesterday、+2d 或 YYYY-MM-DD）", raw)
}

func parsePositiveInt(s string) (int, error) {
	n := 0
	if s == "" {
		return 0, errors.New("empty")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int(r-'0')
	}
	return n, nil
}

func resolveListDateWindow(dateStr string, todayFlag, tomorrowFlag bool, fromStr, toStr string, days int, now time.Time) (*time.Time, *time.Time, error) {
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	if todayFlag {
		dateStr = "today"
	} else if tomorrowFlag {
		dateStr = "tomorrow"
	}
	if strings.TrimSpace(dateStr) != "" {
		day, err := parseTodoDateDay(dateStr, now)
		if err != nil {
			return nil, nil, err
		}
		end := day.AddDate(0, 0, 1)
		return &day, &end, nil
	}
	if days > 0 {
		end := today.AddDate(0, 0, days)
		return &today, &end, nil
	}
	var from, to *time.Time
	if strings.TrimSpace(fromStr) != "" {
		d, err := parseTodoDateDay(fromStr, now)
		if err != nil {
			return nil, nil, fmt.Errorf("--from: %w", err)
		}
		from = &d
	}
	if strings.TrimSpace(toStr) != "" {
		d, err := parseTodoDateDay(toStr, now)
		if err != nil {
			return nil, nil, fmt.Errorf("--to: %w", err)
		}
		end := d.AddDate(0, 0, 1)
		to = &end
	}
	if from != nil && to != nil && !to.After(*from) {
		return nil, nil, errors.New("--to 日期不能早于 --from")
	}
	return from, to, nil
}

func newTodoCommand(deps Dependencies) *cobra.Command {
	todoCmd := &cobra.Command{
		Use:   "todo",
		Short: "管理 Microsoft To Do 提醒与待办任务",
	}

	listsCmd := &cobra.Command{
		Use:   "lists",
		Short: "列出所有 Microsoft To Do 任务列表",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			lists, err := todoClient(deps).ListLists(cmd.Context())
			if err != nil {
				return err
			}
			return writeJSON(deps, map[string]any{
				"count": len(lists),
				"lists": lists,
			})
		},
	}

	var listName, listStatus, listQuery, listDate, listFrom, listTo string
	var listAll, listToday, listTomorrow bool
	var listDays int
	listCmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "查询 Microsoft To Do 任务列表（支持按日期筛选）",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			now := deps.Now()
			from, to, err := resolveListDateWindow(listDate, listToday, listTomorrow, listFrom, listTo, listDays, now)
			if err != nil {
				return err
			}
			client := todoClient(deps)
			listID, err := client.ResolveListID(cmd.Context(), listName)
			if err != nil {
				return err
			}
			st := strings.ToLower(strings.TrimSpace(listStatus))
			if listAll && !cmd.Flags().Changed("status") {
				st = "all"
			}
			includeCompleted := listAll || st == "completed" || st == "all"
			tasks, err := client.ListTasks(cmd.Context(), listID, todo.ListOptions{
				IncludeCompleted: includeCompleted,
				Status:           st,
				From:             from,
				To:               to,
			})
			if err != nil {
				return err
			}
			q := strings.ToLower(strings.TrimSpace(listQuery))
			filtered := make([]todo.Task, 0, len(tasks))
			for _, t := range tasks {
				if st == "completed" && t.Status != "completed" {
					continue
				}
				if st == "active" && t.Status == "completed" {
					continue
				}
				if q != "" {
					hay := strings.ToLower(t.Title)
					if t.Body != nil {
						hay += "\n" + strings.ToLower(t.Body.Content)
					}
					if !strings.Contains(hay, q) {
						continue
					}
				}
				filtered = append(filtered, t)
			}
			resp := map[string]any{
				"listId": listID,
				"count":  len(filtered),
				"tasks":  filtered,
			}
			if from != nil {
				resp["from"] = from.Format("2006-01-02")
			}
			if to != nil {
				resp["to"] = to.AddDate(0, 0, -1).Format("2006-01-02")
			}
			return writeJSON(deps, resp)
		},
	}
	listCmd.Flags().StringVar(&listName, "list", "", "任务列表名称或 ID（默认使用默认列表）")
	listCmd.Flags().StringVarP(&listDate, "date", "d", "", "按日期查询（today、tomorrow、yesterday、+2d 或 YYYY-MM-DD）")
	listCmd.Flags().BoolVar(&listToday, "today", false, "仅查询今天的任务")
	listCmd.Flags().BoolVar(&listTomorrow, "tomorrow", false, "仅查询明天的任务")
	listCmd.Flags().StringVar(&listFrom, "from", "", "起始日期（YYYY-MM-DD 或 today/tomorrow）")
	listCmd.Flags().StringVar(&listTo, "to", "", "结束日期（含当天，YYYY-MM-DD）")
	listCmd.Flags().IntVar(&listDays, "days", 0, "查询从今天起未来 N 天的任务（如 --days 7）")
	listCmd.Flags().BoolVar(&listAll, "all", false, "包含已完成任务")
	listCmd.Flags().StringVar(&listStatus, "status", "active", "按状态筛选：active、completed、all")
	listCmd.Flags().StringVar(&listQuery, "query", "", "按标题或备注关键词筛选")

	var createList, createNotes, createRemind, createDue, createRepeat, createWeekdays, createImportance string
	var createInterval, createDay, createMonth int
	createCmd := &cobra.Command{
		Use:     "create <title>",
		Aliases: []string{"add", "new"},
		Short:   "创建 Microsoft To Do 任务或提醒",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			now := deps.Now()
			title := strings.TrimSpace(strings.Join(args, " "))
			imp, err := validateImportance(createImportance)
			if err != nil {
				return err
			}
			var remindAt, dueAt *time.Time
			if createRemind != "" {
				t, err := parseTodoTime(createRemind, now)
				if err != nil {
					return fmt.Errorf("--remind: %w", err)
				}
				remindAt = &t
			}
			if createDue != "" {
				t, err := parseTodoTime(createDue, now)
				if err != nil {
					return fmt.Errorf("--due: %w", err)
				}
				dueAt = &t
			}
			anchor := now
			if remindAt != nil {
				anchor = *remindAt
			} else if dueAt != nil {
				anchor = *dueAt
			}
			rec, err := buildRecurrence(createRepeat, createInterval, createWeekdays, createDay, createMonth, anchor)
			if err != nil {
				return err
			}
			client := todoClient(deps)
			listID, err := client.ResolveListID(cmd.Context(), createList)
			if err != nil {
				return err
			}
			task, err := client.CreateTask(cmd.Context(), listID, todo.CreateInput{
				Title:      title,
				Notes:      createNotes,
				Importance: imp,
				RemindAt:   remindAt,
				DueAt:      dueAt,
				Recurrence: rec,
			})
			if err != nil {
				return err
			}
			return writeJSON(deps, map[string]any{
				"listId": listID,
				"task":   task,
			})
		},
	}
	createCmd.Flags().StringVar(&createList, "list", "", "任务列表名称或 ID")
	createCmd.Flags().StringVarP(&createNotes, "notes", "n", "", "任务备注")
	createCmd.Flags().StringVarP(&createRemind, "remind", "r", "", "提醒时间（YYYY-MM-DD HH:MM、HH:MM、RFC3339 或 10m/1h）")
	createCmd.Flags().StringVarP(&createDue, "due", "d", "", "截止时间")
	createCmd.Flags().StringVar(&createRepeat, "repeat", "", "重复周期：daily、weekly、monthly、yearly")
	createCmd.Flags().IntVar(&createInterval, "interval", 1, "重复间隔（默认 1）")
	createCmd.Flags().StringVar(&createWeekdays, "weekdays", "", "每周重复星期（如 1,3,5 或 mon,wed,fri）")
	createCmd.Flags().IntVar(&createDay, "day", 0, "每月/每年第几日（1-31）")
	createCmd.Flags().IntVar(&createMonth, "month", 0, "每年第几月（1-12）")
	createCmd.Flags().StringVar(&createImportance, "importance", "", "重要性：low、normal、high")

	var updList, updTitle, updNotes, updStatus, updRemind, updDue, updRepeat, updWeekdays, updImportance string
	var updInterval, updDay, updMonth int
	var updNoRemind, updNoDue, updNoRepeat bool
	updateCmd := &cobra.Command{
		Use:     "update <task-id>",
		Aliases: []string{"edit"},
		Short:   "修改 Microsoft To Do 任务",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			now := deps.Now()
			var in todo.UpdateInput
			if cmd.Flags().Changed("title") {
				in.Title = &updTitle
			}
			if cmd.Flags().Changed("notes") {
				in.Notes = &updNotes
			}
			if cmd.Flags().Changed("status") {
				st, err := validateStatus(updStatus)
				if err != nil {
					return err
				}
				in.Status = &st
			}
			if cmd.Flags().Changed("importance") {
				imp, err := validateImportance(updImportance)
				if err != nil {
					return err
				}
				in.Importance = &imp
			}
			if updNoRemind {
				in.ClearReminder = true
			} else if cmd.Flags().Changed("remind") {
				t, err := parseTodoTime(updRemind, now)
				if err != nil {
					return fmt.Errorf("--remind: %w", err)
				}
				in.RemindAt = &t
			}
			if updNoDue {
				in.ClearDue = true
			} else if cmd.Flags().Changed("due") {
				t, err := parseTodoTime(updDue, now)
				if err != nil {
					return fmt.Errorf("--due: %w", err)
				}
				in.DueAt = &t
			}
			if updNoRepeat {
				in.ClearRecurrence = true
			} else if cmd.Flags().Changed("repeat") {
				anchor := now
				if in.RemindAt != nil {
					anchor = *in.RemindAt
				} else if in.DueAt != nil {
					anchor = *in.DueAt
				}
				rec, err := buildRecurrence(updRepeat, updInterval, updWeekdays, updDay, updMonth, anchor)
				if err != nil {
					return err
				}
				in.Recurrence = rec
			}
			client := todoClient(deps)
			listID, err := client.ResolveListID(cmd.Context(), updList)
			if err != nil {
				return err
			}
			task, err := client.UpdateTask(cmd.Context(), listID, args[0], in)
			if err != nil {
				return err
			}
			return writeJSON(deps, map[string]any{
				"listId": listID,
				"task":   task,
			})
		},
	}
	updateCmd.Flags().StringVar(&updList, "list", "", "任务列表名称或 ID")
	updateCmd.Flags().StringVar(&updTitle, "title", "", "新标题")
	updateCmd.Flags().StringVarP(&updNotes, "notes", "n", "", "新备注")
	updateCmd.Flags().StringVar(&updStatus, "status", "", "新状态：notStarted、inProgress、completed")
	updateCmd.Flags().StringVarP(&updRemind, "remind", "r", "", "新提醒时间")
	updateCmd.Flags().BoolVar(&updNoRemind, "no-remind", false, "关闭提醒")
	updateCmd.Flags().StringVarP(&updDue, "due", "d", "", "新截止时间")
	updateCmd.Flags().BoolVar(&updNoDue, "no-due", false, "清除截止时间")
	updateCmd.Flags().StringVar(&updRepeat, "repeat", "", "新重复周期：daily、weekly、monthly、yearly")
	updateCmd.Flags().IntVar(&updInterval, "interval", 1, "重复间隔（默认 1）")
	updateCmd.Flags().StringVar(&updWeekdays, "weekdays", "", "每周重复星期（如 1,3,5 或 mon,wed,fri）")
	updateCmd.Flags().IntVar(&updDay, "day", 0, "每月/每年第几日（1-31）")
	updateCmd.Flags().IntVar(&updMonth, "month", 0, "每年第几月（1-12）")
	updateCmd.Flags().BoolVar(&updNoRepeat, "no-repeat", false, "清除重复规则")
	updateCmd.Flags().StringVar(&updImportance, "importance", "", "重要性：low、normal、high")

	var doneList string
	completeCmd := &cobra.Command{
		Use:     "complete <task-id>",
		Aliases: []string{"done"},
		Short:   "将任务标记为已完成",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := todoClient(deps)
			listID, err := client.ResolveListID(cmd.Context(), doneList)
			if err != nil {
				return err
			}
			status := "completed"
			task, err := client.UpdateTask(cmd.Context(), listID, args[0], todo.UpdateInput{Status: &status})
			if err != nil {
				return err
			}
			return writeJSON(deps, map[string]any{
				"listId": listID,
				"task":   task,
			})
		},
	}
	completeCmd.Flags().StringVar(&doneList, "list", "", "任务列表名称或 ID")

	var delList string
	deleteCmd := &cobra.Command{
		Use:     "delete <task-id>",
		Aliases: []string{"rm"},
		Short:   "删除 Microsoft To Do 任务",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := todoClient(deps)
			listID, err := client.ResolveListID(cmd.Context(), delList)
			if err != nil {
				return err
			}
			if err := client.DeleteTask(cmd.Context(), listID, args[0]); err != nil {
				return err
			}
			return writeJSON(deps, map[string]any{
				"listId":  listID,
				"deleted": args[0],
				"ok":      true,
			})
		},
	}
	deleteCmd.Flags().StringVar(&delList, "list", "", "任务列表名称或 ID")

	todoCmd.AddCommand(listsCmd, listCmd, createCmd, updateCmd, completeCmd, deleteCmd)
	return todoCmd
}
