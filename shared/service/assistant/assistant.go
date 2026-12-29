// Package assistant is "Ask lnk.by", the AI help assistant (docs/HELP_ASSISTANT.md): a question about the
// product is answered by Claude from a bundled knowledge text (the help content and selected docs), with a
// few READ-ONLY tools scoped to the caller's active organization (usage, links, link stats, router checks,
// billing state). No tool can change anything, so text a member wrote (link targets, page text, router
// names) that tries to instruct the model can at worst produce a wrong answer, never an action.
//
// Privacy: nothing is stored but a count of questions per organization and month (assistant_usage); the
// conversation lives in the browser (sessionStorage) and is sent with each question.
//
// Configuration (environment): ANTHROPIC_API_KEY (none = the assistant is unavailable and everything else
// works), ASSISTANT_MODEL (default claude-haiku-5-5), ASSISTANT_MAX_TOKENS (default 2048),
// ASSISTANT_MAX_TOOL_CALLS (default 4 rounds), ASSISTANT_TIMEOUT (default 60s), ASSISTANT_RATE_PER_MINUTE
// (default 10 per user).
package assistant

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// DefaultModel is the model used when ASSISTANT_MODEL is not set: cheap and fast, enough for help answers.
const DefaultModel = "claude-haiku-5-5"

// Messenger sends one Messages API request. The real one wraps the Anthropic SDK client; tests use a fake,
// so no test ever calls the API.
type Messenger interface {
	New(ctx context.Context, params anthropic.MessageNewParams) (*anthropic.Message, error)
}

// sdkMessenger adapts the SDK's MessageService.
type sdkMessenger struct{ client anthropic.Client }

func (m sdkMessenger) New(ctx context.Context, params anthropic.MessageNewParams) (*anthropic.Message, error) {
	return m.client.Messages.New(ctx, params)
}

// Settings are the limits of one deployment, from the environment.
type Settings struct {
	Model         string
	MaxTokens     int64
	MaxToolRounds int
	Timeout       time.Duration
	RatePerMinute int
}

func envInt(key string, def, lo, hi int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil && n >= lo && n <= hi {
		return n
	}
	return def
}

// SettingsFromEnv reads the limits (defaults for anything missing or out of range).
func SettingsFromEnv() Settings {
	s := Settings{
		Model:         strings.TrimSpace(os.Getenv("ASSISTANT_MODEL")),
		MaxTokens:     int64(envInt("ASSISTANT_MAX_TOKENS", 2048, 256, 16000)),
		MaxToolRounds: envInt("ASSISTANT_MAX_TOOL_CALLS", 4, 0, 10),
		Timeout:       60 * time.Second,
		RatePerMinute: envInt("ASSISTANT_RATE_PER_MINUTE", 10, 1, 1000),
	}
	if s.Model == "" {
		s.Model = DefaultModel
	}
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("ASSISTANT_TIMEOUT"))); err == nil && d >= 5*time.Second && d <= 5*time.Minute {
		s.Timeout = d
	}
	return s
}

var (
	mu        sync.RWMutex
	messenger Messenger
	settings  Settings
	loaded    bool
)

func load() {
	if loaded {
		return
	}
	loaded = true
	settings = SettingsFromEnv()
	// Only an explicit key turns the assistant on: a server must not pick up a developer's own sign-in.
	if key := strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")); key != "" {
		messenger = sdkMessenger{client: anthropic.NewClient(option.WithAPIKey(key), option.WithMaxRetries(1))}
	}
}

// current returns the messenger (nil = not configured) and the settings.
func current() (Messenger, Settings) {
	mu.RLock()
	if loaded {
		defer mu.RUnlock()
		return messenger, settings
	}
	mu.RUnlock()
	mu.Lock()
	defer mu.Unlock()
	load()
	return messenger, settings
}

// Use replaces the messenger and settings (tests; nil m = not configured); zero settings take the defaults
// (MaxToolRounds 0 stays 0: no tools).
func Use(m Messenger, s Settings) {
	mu.Lock()
	defer mu.Unlock()
	def := SettingsFromEnv()
	if s.Model == "" {
		s.Model = def.Model
	}
	if s.MaxTokens <= 0 {
		s.MaxTokens = def.MaxTokens
	}
	if s.Timeout <= 0 {
		s.Timeout = def.Timeout
	}
	if s.RatePerMinute <= 0 {
		s.RatePerMinute = def.RatePerMinute
	}
	loaded, messenger, settings = true, m, s
}

// Configured reports whether an API key is set (the assistant can answer at all).
func Configured() bool {
	m, _ := current()
	return m != nil
}

// CurrentSettings returns the deployment's limits.
func CurrentSettings() Settings {
	_, s := current()
	return s
}

// ErrUnavailable: no API key is configured (503).
var ErrUnavailable = errors.New("the assistant is not configured")

// --- monthly allowance -----------------------------------------------------------------------------------

// Month is the first day of t's calendar month, UTC: the period questions are counted in.
func Month(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// LimitError is the refusal at the allowance, worded like the other plan limits so the web offers Upgrade
// and the Referral bonus ("… quota of N reached for plan P").
func LimitError(limit, plan int) error {
	if limit == 0 {
		return fmt.Errorf("%w: the AI assistant is not available on plan %d", service.ErrForbidden, plan)
	}
	return fmt.Errorf("%w: assistant question quota of %d reached for plan %d", service.ErrForbidden, limit, plan)
}

// Reserve counts one question for the organization in now's month, refusing at limit (-1 = unlimited,
// 0 = not available), and returns the questions used this month including this one. The check and the
// increment are one statement, so concurrent questions can't overrun the allowance.
func Reserve(ctx context.Context, org uuid.UUID, limit, plan int, now time.Time) (int, error) {
	if limit == 0 {
		return 0, LimitError(limit, plan)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var used int
	err = conn.QueryRow(ctx, `INSERT INTO assistant_usage (organization_id, month, questions) VALUES ($1, $2, 1)
		ON CONFLICT (organization_id, month) DO UPDATE SET questions = assistant_usage.questions + 1, updated_at = now()
		WHERE $3::int < 0 OR assistant_usage.questions < $3::int
		RETURNING questions`, org, Month(now), limit).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, LimitError(limit, plan)
	}
	if err != nil {
		return 0, fmt.Errorf("failed to count the question: %w", err)
	}
	return used, nil
}

// Release gives back a question that got no answer (the API failed or timed out).
func Release(ctx context.Context, org uuid.UUID, now time.Time) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, `UPDATE assistant_usage SET questions = questions - 1, updated_at = now()
		WHERE organization_id = $1 AND month = $2 AND questions > 0`, org, Month(now))
	return err
}

// Used returns the questions the organization asked in now's month.
func Used(ctx context.Context, org uuid.UUID, now time.Time) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var used int
	err = conn.QueryRow(ctx, "SELECT COALESCE((SELECT questions FROM assistant_usage WHERE organization_id = $1 AND month = $2), 0)",
		org, Month(now)).Scan(&used)
	return used, err
}

// OrgQuestions is one organization's questions in a month (superadmin overview).
type OrgQuestions struct {
	OrgID     uuid.UUID `json:"orgId"`
	Name      string    `json:"name"`
	Questions int       `json:"questions"`
}

// Platform is the assistant's use across the platform in a month (System settings).
type Platform struct {
	Configured    bool           `json:"configured"`
	Model         string         `json:"model"`
	Month         string         `json:"month"` // YYYY-MM
	Questions     int            `json:"questions"`
	Organizations int            `json:"organizations"`
	Top           []OrgQuestions `json:"top"` // the busiest organizations, at most 10
}

// PlatformUsage sums now's month over every organization.
func PlatformUsage(ctx context.Context, now time.Time) (*Platform, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	m := Month(now)
	_, s := current()
	out := &Platform{Configured: Configured(), Model: s.Model, Month: m.Format("2006-01"), Top: []OrgQuestions{}}
	if err := conn.QueryRow(ctx, "SELECT COALESCE(SUM(questions), 0), count(*) FILTER (WHERE questions > 0) FROM assistant_usage WHERE month = $1", m).
		Scan(&out.Questions, &out.Organizations); err != nil {
		return nil, fmt.Errorf("failed to sum assistant usage: %w", err)
	}
	rows, err := conn.Query(ctx, `SELECT u.organization_id, o.name, u.questions FROM assistant_usage u JOIN organization o ON o.id = u.organization_id
		WHERE u.month = $1 AND u.questions > 0 ORDER BY u.questions DESC, o.name LIMIT 10`, m)
	if err != nil {
		return nil, fmt.Errorf("failed to list assistant usage: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var q OrgQuestions
		if err := rows.Scan(&q.OrgID, &q.Name, &q.Questions); err != nil {
			return nil, err
		}
		out.Top = append(out.Top, q)
	}
	return out, rows.Err()
}
