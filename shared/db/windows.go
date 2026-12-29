package db

// The click-limit windows, as SQL expressions (timestamptz): a daily limit counts the clicks since the start
// of the current UTC calendar day (it resets at UTC midnight), an hourly limit the clicks since the start of
// the current UTC hour. The redirect's limit check (shorturl.RetrieveValidSQL) and the links list's counts
// (stats.Counts) both use these, so what the list shows is what the redirect enforces.
const (
	DayStartUTC  = "date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'"
	HourStartUTC = "date_trunc('hour', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'"
)
