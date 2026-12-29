package stats

import (
	"log/slog"
	"strings"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/notify"
	"github.com/mileusna/useragent"
)

// Limit periods of LimitsReached.
const (
	LimitTotal = "total"
	LimitDay   = "day"
	LimitHour  = "hour"
)

// notifyStmts are the notification events of a human click (link.clicked, and link.limit_reached for each
// limit the click used up), as statements for the same round trip as the counters. A bot click has none:
// bots don't count against limits (shorturl.RetrieveValidSQL), so a bot never uses one up. Each writes
// nothing unless a subscription of the organization listens to it, so a click costs no extra round
// trip and no row when nobody subscribed. A failure to build one only skips it.
func notifyStmts(e Event) []db.Stmt {
	if e.OrgID == nil {
		return nil // an ownerless (guest) link has no organization to notify
	}
	var out []db.Stmt
	add := func(ev notify.Event, err error, opts ...notify.Option) {
		if err == nil {
			var st db.Stmt
			if st, err = notify.PublishStmt(ev, opts...); err == nil {
				out = append(out, st)
				return
			}
		}
		slog.Warn("skipping a click notification", "key", e.Key, "error", err)
	}
	ts := e.Timestamp.UTC()
	link := notify.Link{Key: e.Key, ShortURL: e.ShortURL, Target: e.Target}
	source := "/shorturls/" + e.Key

	if IsBot(e.UserAgent) {
		return nil
	}
	ua := useragent.Parse(e.UserAgent)
	ref := NormalizeReferrer(e.Referer, e.Host)
	if ref == ValueDirect || ref == ValueOther {
		ref = ""
	}
	c := notify.Click{
		Key: e.Key, ShortURL: e.ShortURL, Target: e.Target, Time: ts,
		Country: strings.ToUpper(strings.TrimSpace(e.Country)), Device: deviceOf(ua), OS: osOf(ua), Browser: browserOf(ua),
		Referrer: ref, Ref: Sanitize(e.Ref), UTMSource: Sanitize(e.UTMSource), UTMMedium: Sanitize(e.UTMMedium), UTMCampaign: Sanitize(e.UTMCampaign),
	}
	if c.Country == "UNKNOWN" {
		c.Country = ""
	}
	if e.QR != nil {
		qr := Sanitize(*e.QR)
		c.QR = &qr
	}
	ev, err := notify.NewEvent(notify.TypeLinkClicked, *e.OrgID, source, c)
	add(ev, err)

	for _, period := range e.LimitsReached {
		bucket := ""
		switch period {
		case LimitDay:
			bucket = ts.Format("2006-01-02")
		case LimitHour:
			bucket = ts.Format("2006-01-02T15")
		case LimitTotal:
		default:
			continue
		}
		ev, err := notify.NewEvent(notify.TypeLinkLimitReached, *e.OrgID, source, notify.LimitData{Link: link, Period: period, Bucket: bucket})
		add(ev, err, notify.WithDedupeKey("limit:"+e.Key+":"+period+":"+bucket))
	}
	return out
}
