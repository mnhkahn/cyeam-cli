package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/mnhkahn/cyeam-cli/internal/todo"
)

type fakeTodoClient struct {
	lists       []todo.TaskList
	tasks       []todo.Task
	lastListOpt todo.ListOptions
	lastCreated todo.CreateInput
	lastUpdated todo.UpdateInput
	lastTaskID  string
	deletedID   string
}

func (f *fakeTodoClient) ListLists(ctx context.Context) ([]todo.TaskList, error) {
	return f.lists, nil
}
func (f *fakeTodoClient) ResolveListID(ctx context.Context, listRef string) (string, error) {
	if listRef != "" {
		return listRef, nil
	}
	return "default-list", nil
}
func (f *fakeTodoClient) ListTasks(ctx context.Context, listID string, opts todo.ListOptions) ([]todo.Task, error) {
	f.lastListOpt = opts
	var out []todo.Task
	for _, t := range f.tasks {
		if !opts.IncludeCompleted && t.Status == "completed" {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}
func (f *fakeTodoClient) CreateTask(ctx context.Context, listID string, in todo.CreateInput) (todo.Task, error) {
	f.lastCreated = in
	return todo.Task{ID: "new-1", Title: in.Title, Status: "notStarted", IsReminderOn: in.RemindAt != nil}, nil
}
func (f *fakeTodoClient) UpdateTask(ctx context.Context, listID, taskID string, in todo.UpdateInput) (todo.Task, error) {
	f.lastTaskID = taskID
	f.lastUpdated = in
	title := "喝水"
	if in.Title != nil {
		title = *in.Title
	}
	status := "notStarted"
	if in.Status != nil {
		status = *in.Status
	}
	return todo.Task{ID: taskID, Title: title, Status: status}, nil
}
func (f *fakeTodoClient) DeleteTask(ctx context.Context, listID, taskID string) error {
	f.deletedID = taskID
	return nil
}

func TestTodoCommandsCreateListUpdateDelete(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	fixedNow := time.Date(2026, 12, 4, 10, 0, 0, 0, loc)
	fake := &fakeTodoClient{
		lists: []todo.TaskList{{ID: "default-list", DisplayName: "Tasks", WellknownListName: "defaultList"}},
		tasks: []todo.Task{
			{ID: "t1", Title: "喝水", Status: "notStarted", IsReminderOn: true},
			{ID: "t2", Title: "旧任务", Status: "completed"},
		},
	}

	run := func(args ...string) map[string]any {
		t.Helper()
		var out bytes.Buffer
		cmd := NewRootCommand(Dependencies{
			Stdout: &out,
			Now:    func() time.Time { return fixedNow },
			Todo:   func() TodoClient { return fake },
		})
		cmd.SetArgs(append([]string{"--no-analytics"}, args...))
		if err := cmd.Execute(); err != nil {
			t.Fatalf("cyeam %v failed: %v", args, err)
		}
		var env struct {
			OK   bool           `json:"ok"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal %s: %v", out.String(), err)
		}
		if !env.OK {
			t.Fatalf("expected ok=true, got %s", out.String())
		}
		return env.Data
	}

	// list active
	data := run("todo", "list")
	if data["count"].(float64) != 1 {
		t.Fatalf("expected 1 active task, got %+v", data)
	}
	// list all
	all := run("todo", "list", "--all")
	if all["count"].(float64) != 2 {
		t.Fatalf("expected 2 total tasks, got %+v", all)
	}

	// list today & tomorrow
	todayResp := run("todo", "list", "--today")
	if todayResp["from"] != "2026-12-04" || todayResp["to"] != "2026-12-04" {
		t.Fatalf("expected today range 2026-12-04, got %+v", todayResp)
	}
	if fake.lastListOpt.From == nil || fake.lastListOpt.To == nil {
		t.Fatalf("expected From/To passed to ListTasks, got %+v", fake.lastListOpt)
	}
	tomorrowResp := run("todo", "list", "--tomorrow")
	if tomorrowResp["from"] != "2026-12-05" || tomorrowResp["to"] != "2026-12-05" {
		t.Fatalf("expected tomorrow range 2026-12-05, got %+v", tomorrowResp)
	}
	dateResp := run("todo", "list", "--date", "2026-12-08")
	if dateResp["from"] != "2026-12-08" || dateResp["to"] != "2026-12-08" {
		t.Fatalf("expected date range 2026-12-08, got %+v", dateResp)
	}
	daysResp := run("todo", "list", "--days", "3")
	if daysResp["from"] != "2026-12-04" || daysResp["to"] != "2026-12-06" {
		t.Fatalf("expected 3-day range 2026-12-04..2026-12-06, got %+v", daysResp)
	}

	// create recurring reminder
	created := run("todo", "create", "周会", "--notes", "同步进度", "--remind", "2026-12-05 09:30", "--repeat", "weekly", "--weekdays", "1,3,5")
	if created["task"].(map[string]any)["id"] != "new-1" {
		t.Fatalf("unexpected create output: %+v", created)
	}
	if fake.lastCreated.RemindAt == nil || fake.lastCreated.Recurrence == nil || len(fake.lastCreated.Recurrence.Pattern.DaysOfWeek) != 3 {
		t.Fatalf("unexpected CreateInput: %+v", fake.lastCreated)
	}

	// update title & status
	updated := run("todo", "update", "t1", "--title", "多喝水", "--status", "completed", "--no-remind")
	if fake.lastTaskID != "t1" || fake.lastUpdated.Title == nil || *fake.lastUpdated.Title != "多喝水" || !fake.lastUpdated.ClearReminder {
		t.Fatalf("unexpected UpdateInput: %+v", fake.lastUpdated)
	}
	if updated["task"].(map[string]any)["status"] != "completed" {
		t.Fatalf("unexpected update output: %+v", updated)
	}

	// delete
	run("todo", "delete", "t1")
	if fake.deletedID != "t1" {
		t.Fatalf("expected deletedID=t1, got %q", fake.deletedID)
	}
}
