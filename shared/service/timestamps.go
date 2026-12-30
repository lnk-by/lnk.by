package service

import "time"

// Timestamps holds the DB-managed audit timestamps. Embed it in an entity to
// expose created_at/updated_at in the API. They are populated on read (add the
// columns to the entity's SELECTs and &CreatedAt/&UpdatedAt to FieldsPtrs) and
// never written by the application — the database sets created_at via
// DEFAULT now() and updated_at via a BEFORE UPDATE trigger.
//
// Embedding Timestamps makes the entity Returning, so its CreateSQL and UpdateSQL
// must end with ReturningTimestamps: the generic Create/Update then read the stored
// values back instead of answering with zero times.
type Timestamps struct {
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ReturningTimestamps is the RETURNING clause of an INSERT or UPDATE of an entity
// that embeds Timestamps; ReturningPtrs are its scan targets.
const ReturningTimestamps = " RETURNING created_at, updated_at"

func (ts *Timestamps) ReturningPtrs() []any {
	return []any{&ts.CreatedAt, &ts.UpdatedAt}
}
