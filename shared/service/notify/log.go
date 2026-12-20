package notify

import "log/slog"

func logPublishError(e Event, err error) {
	slog.Warn("failed to publish a notification event", "type", e.Type, "org", e.OrgID, "error", err)
}
