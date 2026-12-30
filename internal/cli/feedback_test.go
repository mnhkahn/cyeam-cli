package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mnhkahn/cyeam-cli/internal/feedback"
	"github.com/mnhkahn/cyeam-cli/internal/version"
)

type fakeFeedbackSubmitter struct {
	lastInput feedback.Input
	result    feedback.Result
	err       error
}

func (f *fakeFeedbackSubmitter) Submit(_ context.Context, in feedback.Input) (feedback.Result, error) {
	f.lastInput = in
	if f.err != nil {
		return feedback.Result{}, f.err
	}
	return f.result, nil
}

func TestFeedbackCommandJSONEnvelope(t *testing.T) {
	t.Setenv("CYEAM_CLI_NO_UPDATE_NOTIFIER", "1")
	stub := &fakeFeedbackSubmitter{
		result: feedback.Result{
			FeedbackID: "fb_123456abcdef",
			Title:      "tv command empty",
			Type:       feedback.TypeBug,
			Contact:    "dev@example.com",
		},
	}

	var out bytes.Buffer
	root := NewRootCommand(Dependencies{
		Stdout:   &out,
		Feedback: stub,
		VersionInfo: func() version.Info {
			return version.Info{Version: "v1.2.0", Commit: "deadbee", GOOS: "darwin", GOARCH: "arm64"}
		},
	})
	root.SetArgs([]string{"feedback", "tv command empty", "--body", "no games returned", "--contact", "dev@example.com"})
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if stub.lastInput.Title != "tv command empty" || stub.lastInput.Body != "no games returned" || stub.lastInput.Contact != "dev@example.com" {
		t.Fatalf("unexpected input: %+v", stub.lastInput)
	}
	if stub.lastInput.Version.Version != "v1.2.0" {
		t.Fatalf("unexpected version: %+v", stub.lastInput.Version)
	}

	var env struct {
		OK   bool            `json:"ok"`
		Data feedback.Result `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal envelope: %v\nraw: %s", err, out.String())
	}
	if !env.OK || env.Data.FeedbackID != "fb_123456abcdef" {
		t.Fatalf("unexpected envelope: %+v", env)
	}
}

func TestFeedbackCommandBugAliasPrettyDryRun(t *testing.T) {
	t.Setenv("CYEAM_CLI_NO_UPDATE_NOTIFIER", "1")
	stub := &fakeFeedbackSubmitter{
		result: feedback.Result{
			Title:   "crash on empty input",
			Type:    feedback.TypeBug,
			Body:    "repro steps",
			Contact: "me@example.com",
			DryRun:  true,
		},
	}

	var out bytes.Buffer
	root := NewRootCommand(Dependencies{Stdout: &out, Feedback: stub})
	root.SetArgs([]string{"bug", "--title", "crash on empty input", "--dry-run", "--pretty"})
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got := out.String()
	for _, want := range []string{"[dry-run]", "crash on empty input", "repro steps", "me@example.com"} {
		if !strings.Contains(got, want) {
			t.Fatalf("pretty output missing %q:\n%s", want, got)
		}
	}
}

func TestFeedbackCommandPrettyReceipt(t *testing.T) {
	t.Setenv("CYEAM_CLI_NO_UPDATE_NOTIFIER", "1")
	stub := &fakeFeedbackSubmitter{
		result: feedback.Result{
			FeedbackID: "fb_123456abcdef",
		},
	}

	var out bytes.Buffer
	root := NewRootCommand(Dependencies{Stdout: &out, Feedback: stub})
	root.SetArgs([]string{"feedback", "hello", "--pretty"})
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "Feedback submitted") || !strings.Contains(got, "fb_123456abcdef") {
		t.Fatalf("unexpected pretty output:\n%s", got)
	}
}

func TestFeedbackCommandBodyFromFileAndStdin(t *testing.T) {
	t.Setenv("CYEAM_CLI_NO_UPDATE_NOTIFIER", "1")

	bodyFile := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(bodyFile, []byte("from file body"), 0600); err != nil {
		t.Fatal(err)
	}

	stub := &fakeFeedbackSubmitter{
		result: feedback.Result{FeedbackID: "fb_filetest01"},
	}
	var out bytes.Buffer
	root := NewRootCommand(Dependencies{Stdout: &out, Feedback: stub})
	root.SetArgs([]string{"feedback", "file test", "--body-file", bodyFile})
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute --body-file: %v", err)
	}
	if stub.lastInput.Body != "from file body" {
		t.Fatalf("body = %q, want from file body", stub.lastInput.Body)
	}

	out.Reset()
	root = NewRootCommand(Dependencies{Stdout: &out, Feedback: stub})
	root.SetIn(strings.NewReader("from stdin body"))
	root.SetArgs([]string{"feedback", "stdin test", "--body", "-"})
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute --body -: %v", err)
	}
	if stub.lastInput.Body != "from stdin body" {
		t.Fatalf("body = %q, want from stdin body", stub.lastInput.Body)
	}
}

func TestFeedbackCommandErrors(t *testing.T) {
	t.Setenv("CYEAM_CLI_NO_UPDATE_NOTIFIER", "1")
	cases := [][]string{
		{"feedback"},
		{"feedback", "pos title", "--title", "flag title"},
		{"feedback", "title", "--body", "a", "--body-file", "b.txt"},
	}
	for _, args := range cases {
		root := NewRootCommand(Dependencies{Feedback: &fakeFeedbackSubmitter{}})
		root.SetIn(strings.NewReader(""))
		root.SetArgs(args)
		if err := root.Execute(); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}
}

func TestPromptFeedbackInput(t *testing.T) {
	in := strings.NewReader("feature\nAdd dark mode\nPlease support dark mode\nme@example.com\n")
	var errOut bytes.Buffer
	got, err := promptFeedbackInput(in, &errOut, feedback.TypeBug, "", "")
	if err != nil {
		t.Fatalf("promptFeedbackInput: %v", err)
	}
	if got.Type != "feature" || got.Title != "Add dark mode" || got.Body != "Please support dark mode" || got.Contact != "me@example.com" {
		t.Fatalf("unexpected prompted result: %+v", got)
	}
}
