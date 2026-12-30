// Package conversion records leads and sales that happen on a customer's own site and attributes them to the
// short-link click that brought the visitor (docs/CONVERSIONS.md).
//
// The redirect sends a click id to the target (lnk_cid, shared/service/clickid) when the link tracks
// conversions. The customer's server (API token) or its pages (lnkby.js with a publishable key) report a lead
// or a sale back with that id and/or their own customer id. A lead attaches the customer to the click; a later
// sale for the customer is credited to the customer's first or last attributed click (the organization's
// model) within the attribution window.
package conversion

import (
	"context"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Model is how a conversion picks among a customer's clicks.
type Model string

const (
	ModelLast  Model = "last"  // the latest attributed click (default)
	ModelFirst Model = "first" // the first attributed click
)

// Window bounds, in days.
const (
	MinWindowDays     = 1
	MaxWindowDays     = 365
	DefaultWindowDays = 90
)

// Settings are an organization's conversion-tracking settings.
type Settings struct {
	// Enabled is the default for links whose own setting is "inherit": append lnk_cid to the target.
	Enabled bool `json:"enabled"`
	// Model is the attribution model: "last" (default) or "first" click.
	Model Model `json:"model"`
	// WindowDays: a conversion is credited to a click at most this many days old (1–365, default 90).
	WindowDays int `json:"windowDays"`
}

// Validate checks the model and the window; an empty model means last click.
func (s *Settings) Validate() error {
	if s.Model == "" {
		s.Model = ModelLast
	}
	if s.Model != ModelLast && s.Model != ModelFirst {
		return fmt.Errorf("%w: model must be %q or %q", service.ErrValidation, ModelLast, ModelFirst)
	}
	if s.WindowDays < MinWindowDays || s.WindowDays > MaxWindowDays {
		return fmt.Errorf("%w: windowDays must be between %d and %d", service.ErrValidation, MinWindowDays, MaxWindowDays)
	}
	return nil
}

// GetSettings reads an organization's settings.
func GetSettings(ctx context.Context, org uuid.UUID) (Settings, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Settings{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return getSettings(ctx, conn, org)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func getSettings(ctx context.Context, q querier, org uuid.UUID) (Settings, error) {
	var s Settings
	var model string
	err := q.QueryRow(ctx, "SELECT conversion_tracking, conversion_model, conversion_window_days FROM organization WHERE id = $1", org).
		Scan(&s.Enabled, &model, &s.WindowDays)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return s, fmt.Errorf("%w: organization %v", service.ErrNotFound, org)
	case err != nil:
		return s, fmt.Errorf("failed to read conversion settings: %w", err)
	}
	s.Model = Model(model)
	return s, nil
}

// SetSettings replaces an organization's settings. Links with their own on/off setting are unaffected.
func SetSettings(ctx context.Context, org uuid.UUID, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "UPDATE organization SET conversion_tracking = $2, conversion_model = $3, conversion_window_days = $4 WHERE id = $1",
		org, s.Enabled, string(s.Model), s.WindowDays)
	if err != nil {
		return fmt.Errorf("failed to set conversion settings: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: organization %v", service.ErrNotFound, org)
	}
	return nil
}
