package feedback

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mnhkahn/cyeam-cli/internal/version"
)

type fakePostHogSender struct {
	err     error
	called  bool
	payload PostHogPayload
}

func (f *fakePostHogSender) Send(_ context.Context, payload PostHogPayload) error {
	f.called = true
	f.payload = payload
	return f.err
}

func sampleVersion() version.Info {
	return version.Info{
		Version: "v1.2.3",
		Commit:  "abc1234",
		GOOS:    "darwin",
		GOARCH:  "arm64",
	}
}

func TestSubmitSendsToPostHog(t *testing.T) {
	ph := &fakePostHogSender{}
	svc := &Service{
		PostHog:    ph,
		GenerateID: func() string { return "fb_deadbeef1234" },
	}

	res, err := svc.Submit(context.Background(), Input{
		Title:   "add export option",
		Body:    "would love csv export",
		Type:    "feature",
		Contact: "user@example.com",
		Version: sampleVersion(),
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if !ph.called {
		t.Fatal("expected posthog sender to be called")
	}
	if res.FeedbackID != "fb_deadbeef1234" || res.Type != TypeFeature || res.Title != "add export option" || res.Contact != "user@example.com" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if ph.payload.FeedbackID != "fb_deadbeef1234" || ph.payload.Body != "would love csv export" || ph.payload.Version.Version != "v1.2.3" {
		t.Fatalf("unexpected posthog payload: %+v", ph.payload)
	}
}

func TestSubmitDryRunDoesNotSend(t *testing.T) {
	ph := &fakePostHogSender{}
	svc := &Service{PostHog: ph}

	res, err := svc.Submit(context.Background(), Input{
		Title:   "preview title",
		Body:    "preview body",
		Contact: "me@example.com",
		DryRun:  true,
		Version: sampleVersion(),
	})
	if err != nil {
		t.Fatalf("Submit dry-run: %v", err)
	}
	if ph.called {
		t.Fatal("dry-run must not send to posthog")
	}
	if !res.DryRun || res.Title != "preview title" || res.Body != "preview body" || res.Contact != "me@example.com" || res.Type != TypeBug {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
}

func TestSubmitValidation(t *testing.T) {
	svc := &Service{PostHog: &fakePostHogSender{}}
	cases := []struct {
		name string
		in   Input
	}{
		{"empty title", Input{}},
		{"too long title", Input{Title: strings.Repeat("a", maxTitleRunes+1)}},
		{"too long body", Input{Title: "ok", Body: strings.Repeat("b", maxBodyBytes+1)}},
		{"too long contact", Input{Title: "ok", Contact: strings.Repeat("c", maxContactRunes+1)}},
		{"bad type", Input{Title: "ok", Type: "invalid"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Submit(context.Background(), tc.in); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestPostHogClientSendSuccess(t *testing.T) {
	var body struct {
		APIKey string `json:"api_key"`
		Batch  []struct {
			DistinctID string                 `json:"distinct_id"`
			Event      string                 `json:"event"`
			Properties map[string]interface{} `json:"properties"`
		} `json:"batch"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/batch/" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	sender := NewPostHogSender(server.URL, "phc_test_token")
	sender.Timeout = 2 * time.Second
	sender.DistinctID = func() string { return "" }

	err := sender.Send(context.Background(), PostHogPayload{
		FeedbackID: "fb_abcdef012345",
		Title:      "hello feedback",
		Body:       "detailed report",
		Type:       TypeBug,
		Contact:    "me@example.com",
		Version:    sampleVersion(),
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if body.APIKey != "phc_test_token" || len(body.Batch) != 1 {
		t.Fatalf("unexpected batch: %+v", body)
	}
	ev := body.Batch[0]
	if ev.Event != PostHogEventName || ev.DistinctID != "fb_abcdef012345" {
		t.Fatalf("unexpected event header: %+v", ev)
	}
	for k, want := range map[string]interface{}{
		"app":                     "cyeam-cli",
		"feedback_id":             "fb_abcdef012345",
		"title":                   "hello feedback",
		"body":                    "detailed report",
		"type":                    TypeBug,
		"contact":                 "me@example.com",
		"cli_version":             "v1.2.3",
		"commit":                  "abc1234",
		"os":                      "darwin",
		"architecture":            "arm64",
		"$process_person_profile": false,
	} {
		if ev.Properties[k] != want {
			t.Errorf("property %s = %v, want %v", k, ev.Properties[k], want)
		}
	}
}

func TestPostHogClientSendReportsHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	sender := NewPostHogSender(server.URL, "phc_test_token")
	sender.Timeout = 2 * time.Second
	sender.DistinctID = func() string { return "existing-install-id" }

	err := sender.Send(context.Background(), PostHogPayload{
		FeedbackID: "fb_err",
		Title:      "boom",
	})
	if err == nil {
		t.Fatal("expected delivery error on HTTP 503")
	}
}
