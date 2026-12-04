package todo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTodoClientCRUDAndAuthError(t *testing.T) {
	var lastMethod, lastPath, lastQuery string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastQuery = r.URL.RawQuery
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/me/todo/lists":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"value": []TaskList{
					{ID: "list-1", DisplayName: "Tasks", WellknownListName: "defaultList"},
					{ID: "list-2", DisplayName: "工作"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/me/todo/lists/list-1/tasks":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"value": []Task{
					{ID: "t1", Title: "喝水", Status: "notStarted", IsReminderOn: true},
					{ID: "t2", Title: "已完成任务", Status: "completed"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/me/todo/lists/list-1/tasks":
			_ = json.NewEncoder(w).Encode(Task{
				ID:           "t3",
				Title:        lastBody["title"].(string),
				Status:       "notStarted",
				IsReminderOn: true,
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/me/todo/lists/list-1/tasks/t3":
			_ = json.NewEncoder(w).Encode(Task{
				ID:     "t3",
				Title:  "新标题",
				Status: "completed",
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/me/todo/lists/list-1/tasks/t3":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClientWithBase(srv.URL, srv.Client(), func(context.Context) (string, error) {
		return "test-token", nil
	})
	ctx := context.Background()

	listID, err := client.ResolveListID(ctx, "")
	if err != nil || listID != "list-1" {
		t.Fatalf("ResolveListID default = (%q, %v), want list-1", listID, err)
	}
	workID, err := client.ResolveListID(ctx, "工作")
	if err != nil || workID != "list-2" {
		t.Fatalf("ResolveListID by name = (%q, %v), want list-2", workID, err)
	}

	active, err := client.ListTasks(ctx, "list-1", ListOptions{Status: "active"})
	if err != nil || len(active) != 1 || active[0].ID != "t1" {
		t.Fatalf("ListTasks active = (%+v, %v)", active, err)
	}
	all, err := client.ListTasks(ctx, "list-1", ListOptions{IncludeCompleted: true, Status: "all"})
	if err != nil || len(all) != 2 {
		t.Fatalf("ListTasks all = (%+v, %v)", all, err)
	}
	dayFrom := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	dayTo := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	_, err = client.ListTasks(ctx, "list-1", ListOptions{Status: "active", From: &dayFrom, To: &dayTo})
	if err != nil {
		t.Fatalf("ListTasks date filter err = %v", err)
	}
	if lastQuery == "" || !containsSubstr(lastQuery, "2026-12-04T00%3A00%3A00") {
		t.Fatalf("expected OData date filter in query, got %q", lastQuery)
	}

	remind := time.Date(2026, 12, 5, 1, 30, 0, 0, time.UTC)
	created, err := client.CreateTask(ctx, "list-1", CreateInput{
		Title:    "周会",
		Notes:    "同步进度",
		RemindAt: &remind,
		Recurrence: &PatternedRecurrence{
			Pattern: RecurrencePattern{Type: "weekly", Interval: 1, DaysOfWeek: []string{"monday"}},
			Range:   RecurrenceRange{Type: "noEnd", StartDate: "2026-12-05"},
		},
	})
	if err != nil || created.ID != "t3" || lastMethod != http.MethodPost {
		t.Fatalf("CreateTask = (%+v, %v)", created, err)
	}
	if lastBody["isReminderOn"] != true {
		t.Fatalf("expected isReminderOn=true, got %+v", lastBody)
	}

	newTitle := "新标题"
	status := "completed"
	updated, err := client.UpdateTask(ctx, "list-1", "t3", UpdateInput{
		Title:  &newTitle,
		Status: &status,
	})
	if err != nil || updated.Status != "completed" || lastPath != "/me/todo/lists/list-1/tasks/t3" {
		t.Fatalf("UpdateTask = (%+v, %v)", updated, err)
	}

	if err := client.DeleteTask(ctx, "list-1", "t3"); err != nil {
		t.Fatalf("DeleteTask err = %v", err)
	}

	badClient := NewClientWithBase(srv.URL, srv.Client(), func(context.Context) (string, error) {
		return "bad", nil
	})
	_, err = badClient.ListLists(ctx)
	if !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired, got %v", err)
	}
}

func containsSubstr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexSubstr(s, sub) >= 0)
}

func indexSubstr(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
