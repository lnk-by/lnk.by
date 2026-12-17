package utils

type Status string

const (
	StatusActive    Status = "active"
	StatusBlocked   Status = "blocked" // disabled by a superadmin or auto-moderation; reversible
	StatusCancelled Status = "cancelled"
	StatusDeleted   Status = "deleted"
)

// ValidStatus reports whether s is a known account/entity status.
func ValidStatus(s Status) bool {
	switch s {
	case StatusActive, StatusBlocked, StatusCancelled, StatusDeleted:
		return true
	}
	return false
}
