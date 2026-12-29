package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/notify/internal/store"
)

// Personal inbox items for named users: what requests with threads (docs/REQUESTS.md) use to tell the other
// side about a new request, a comment or a decision. Unlike alerts they are not deduplicated or resolved.

// Note is one inbox item, put into the inbox of each of UserIDs.
type Note struct {
	OrgID    *uuid.UUID // the organization it belongs to; nil = none (e.g. an appeal of a blocked account)
	UserIDs  []uuid.UUID
	Severity string // info (default) | warning | problem
	Title    string // at most 200 characters (longer is cut)
	Body     string
	Link     string // an in-app route, e.g. /requests/<id>
	Source   string // what made it, e.g. request.created (users can mute it like an alert type)
	Params   map[string]any
}

// NotifyUsersTx adds the note to each user's inbox inside the caller's transaction, so the items exist if and
// only if the change that caused them commits. Duplicate user ids get one item.
func NotifyUsersTx(ctx context.Context, tx Tx, n Note) error {
	if n.Severity == "" {
		n.Severity = SeverityInfo
	}
	switch {
	case n.Severity != SeverityInfo && n.Severity != SeverityWarning && n.Severity != SeverityProblem:
		return validationErr("severity must be info, warning or problem")
	case strings.TrimSpace(n.Title) == "":
		return validationErr("title is required")
	case !alertKeyPattern.MatchString(n.Source) || len(n.Source) > 64:
		return validationErr("source must be a key such as request.created")
	}
	params := []byte("{}")
	if len(n.Params) > 0 {
		b, err := json.Marshal(n.Params)
		if err != nil {
			return fmt.Errorf("failed to marshal the note's params: %w", err)
		}
		params = b
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	seen := map[uuid.UUID]bool{}
	for _, u := range n.UserIDs {
		if u == uuid.Nil || seen[u] {
			continue
		}
		seen[u] = true
		user := u
		it := store.InboxItem{
			OrgID: n.OrgID, Audience: AudienceUser, UserID: &user, Severity: n.Severity, Title: n.Title, Body: n.Body,
			Link: n.Link, Source: n.Source, Params: params, CreatedAt: now,
		}
		if err := store.InsertInboxItem(ctx, tx, &it); err != nil {
			return err
		}
	}
	return nil
}
