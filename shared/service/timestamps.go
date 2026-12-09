package service

import "time"

// Timestamps holds the DB-managed audit timestamps. Embed it in an entity to
// expose created_at/updated_at in the API. They are populated on read (add the
// columns to the entity's SELECTs and &CreatedAt/&UpdatedAt to FieldsPtrs) and
// never written by the application — the database sets created_at via
// DEFAULT now() and updated_at via a BEFORE UPDATE trigger.
type Timestamps struct {
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}
