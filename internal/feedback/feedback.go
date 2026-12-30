package feedback

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/mnhkahn/cyeam-cli/internal/analytics"
	"github.com/mnhkahn/cyeam-cli/internal/version"
	"github.com/posthog/posthog-go"
)

const (
	TypeBug     = "bug"
	TypeFeature = "feature"
	TypeOther   = "other"

	PostHogEventName = "cli_feedback"

	maxTitleRunes   = 256
	maxBodyBytes    = 32 * 1024
	maxContactRunes = 200
)

type Input struct {
	Title   string
	Body    string
	Type    string
	Contact string
	DryRun  bool
	Version version.Info
}

type Result struct {
	FeedbackID string `json:"feedback_id,omitempty"`
	Title      string `json:"title"`
	Type       string `json:"type"`
	Body       string `json:"body,omitempty"`
	Contact    string `json:"contact,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"`
}

type PostHogPayload struct {
	FeedbackID string
	Title      string
	Body       string
	Type       string
	Contact    string
	Version    version.Info
}

type Submitter interface {
	Submit(ctx context.Context, in Input) (Result, error)
}

type PostHogSender interface {
	Send(ctx context.Context, payload PostHogPayload) error
}

type Service struct {
	PostHog    PostHogSender
	GenerateID func() string
}

func NewService() *Service {
	return &Service{
		PostHog: NewPostHogSender(analytics.APIHost, analytics.ProjectToken),
	}
}

func NormalizeType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", TypeBug:
		return TypeBug, nil
	case TypeFeature, "enhancement":
		return TypeFeature, nil
	case TypeOther, "question", "feedback":
		return TypeOther, nil
	default:
		return "", fmt.Errorf("invalid feedback type %q: use bug, feature, or other", raw)
	}
}

func (s *Service) newFeedbackID() string {
	if s.GenerateID != nil {
		return s.GenerateID()
	}
	id := uuid.New()
	return "fb_" + hex.EncodeToString(id[:6])
}

func (s *Service) Submit(ctx context.Context, in Input) (Result, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return Result{}, fmt.Errorf("feedback title is required")
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return Result{}, fmt.Errorf("feedback title exceeds %d characters", maxTitleRunes)
	}
	body := strings.TrimSpace(in.Body)
	if len(body) > maxBodyBytes {
		return Result{}, fmt.Errorf("feedback body exceeds %d bytes", maxBodyBytes)
	}
	contact := strings.TrimSpace(in.Contact)
	if utf8.RuneCountInString(contact) > maxContactRunes {
		return Result{}, fmt.Errorf("contact exceeds %d characters", maxContactRunes)
	}

	kind, err := NormalizeType(in.Type)
	if err != nil {
		return Result{}, err
	}

	res := Result{
		Title:   title,
		Type:    kind,
		Contact: contact,
		DryRun:  in.DryRun,
	}
	if in.DryRun {
		res.Body = body
		return res, nil
	}

	if s.PostHog == nil {
		return Result{}, fmt.Errorf("feedback sender is not configured")
	}
	feedbackID := s.newFeedbackID()
	if err := s.PostHog.Send(ctx, PostHogPayload{
		FeedbackID: feedbackID,
		Title:      title,
		Body:       body,
		Type:       kind,
		Contact:    contact,
		Version:    in.Version,
	}); err != nil {
		return Result{}, fmt.Errorf("submit feedback: %w", err)
	}
	res.FeedbackID = feedbackID
	return res, nil
}

type PostHogClient struct {
	Endpoint   string
	Token      string
	Timeout    time.Duration
	DistinctID func() string
}

func NewPostHogSender(endpoint, token string) *PostHogClient {
	return &PostHogClient{
		Endpoint:   strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		Token:      token,
		Timeout:    8 * time.Second,
		DistinctID: analytics.ExistingInstallationID,
	}
}

type postHogDelivery struct {
	ch chan error
}

func (d postHogDelivery) Success(posthog.APIMessage) {
	select {
	case d.ch <- nil:
	default:
	}
}

func (d postHogDelivery) Failure(_ posthog.APIMessage, err error) {
	if err == nil {
		err = fmt.Errorf("posthog delivery failed")
	}
	select {
	case d.ch <- err:
	default:
	}
}

func (p *PostHogClient) Send(ctx context.Context, payload PostHogPayload) error {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	delivery := make(chan error, 1)
	cfg := posthog.Config{
		Endpoint:           p.Endpoint,
		DisableGeoIP:       posthog.Ptr(false),
		IsServer:           posthog.Ptr(false),
		BatchSize:          1,
		MaxRetries:         posthog.Ptr(0),
		BatchUploadTimeout: timeout,
		ShutdownTimeout:    timeout + time.Second,
		Callback:           postHogDelivery{ch: delivery},
		Logger:             posthog.StdLogger(log.New(io.Discard, "", 0), false),
	}
	phClient, err := posthog.NewWithConfig(p.Token, cfg)
	if err != nil {
		return err
	}

	distinctID := ""
	if p.DistinctID != nil {
		distinctID = p.DistinctID()
	}
	if distinctID == "" {
		distinctID = payload.FeedbackID
	}

	props := posthog.NewProperties().
		Set("app", "cyeam-cli").
		Set("feedback_id", payload.FeedbackID).
		Set("title", payload.Title).
		Set("type", payload.Type).
		Set("cli_version", payload.Version.Version).
		Set("commit", payload.Version.Commit).
		Set("os", payload.Version.GOOS).
		Set("architecture", payload.Version.GOARCH).
		Set("$process_person_profile", false)
	if payload.Body != "" {
		props.Set("body", payload.Body)
	}
	if payload.Contact != "" {
		props.Set("contact", payload.Contact)
	}

	if err := phClient.Enqueue(posthog.Capture{
		DistinctId: distinctID,
		Event:      PostHogEventName,
		Properties: props,
	}); err != nil {
		_ = phClient.Close()
		return err
	}
	if err := phClient.Close(); err != nil {
		return err
	}

	select {
	case err := <-delivery:
		return err
	case <-ctx.Done():
		return ctx.Err()
	default:
		return fmt.Errorf("posthog did not confirm delivery")
	}
}
