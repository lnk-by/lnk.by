package notify

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/notify/internal/filter"
	"github.com/lnk.by/shared/service/notify/internal/samples"
	"github.com/lnk.by/shared/service/notify/internal/send"
	"github.com/lnk.by/shared/service/notify/internal/store"
	"github.com/lnk.by/shared/service/notify/internal/transform"
	"github.com/lnk.by/shared/service/notify/internal/worker"
)

// The management API (routes /notifications/…, docs/NOTIFICATIONS.md). Secrets — webhook URLs of chat
// tools, header values, the Telegram bot token, the signing secret — are never returned after they are
// saved: the views carry masked values, and an update that sends a masked value back keeps the stored one.

// Masked stands in for a secret value in views; sending it back keeps the stored value.
const Masked = "••••••"

// Presets.
const (
	PresetGeneric  = transform.PresetGeneric
	PresetSlack    = transform.PresetSlack
	PresetDiscord  = transform.PresetDiscord
	PresetTeams    = transform.PresetTeams
	PresetTelegram = transform.PresetTelegram
)

// Target is where a subscription delivers; which fields apply depends on the preset.
type Target struct {
	URL      string            `json:"url,omitempty"`      // generic, slack, discord, teams
	Method   string            `json:"method,omitempty"`   // generic: POST (default), PUT, PATCH
	Headers  map[string]string `json:"headers,omitempty"`  // generic: extra headers (values are secrets)
	BotToken string            `json:"botToken,omitempty"` // telegram (secret)
	ChatID   string            `json:"chatId,omitempty"`   // telegram
}

// SubscriptionInput is what a client sends to create or update a subscription.
type SubscriptionInput struct {
	Name       string   `json:"name"`
	Enabled    *bool    `json:"enabled"` // default true
	EventTypes []string `json:"eventTypes"`
	Filter     string   `json:"filter"`
	Preset     string   `json:"preset"`
	Transform  string   `json:"transform"` // "" = the preset's template
	Target     Target   `json:"target"`
}

// Subscription is the API view of a subscription (secrets masked).
type Subscription struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Enabled             bool       `json:"enabled"`
	Status              string     `json:"status"` // active | failing | disabled
	DisabledReason      string     `json:"disabledReason,omitempty"`
	EventTypes          []string   `json:"eventTypes"`
	Filter              string     `json:"filter"`
	Preset              string     `json:"preset"`
	Transform           string     `json:"transform"`
	Target              Target     `json:"target"`
	ConsecutiveFailures int        `json:"consecutiveFailures"`
	FailingSince        *time.Time `json:"failingSince,omitempty"`
	CreatedAt           time.Time  `json:"createdAt"`
	UpdatedAt           time.Time  `json:"updatedAt"`
	// Secret is the signing secret of a generic webhook, returned only by create and rotate-secret.
	Secret string `json:"secret,omitempty"`
}

func validationErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", service.ErrValidation, fmt.Sprintf(format, args...))
}

func newSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "whsec_" + base64.RawURLEncoding.EncodeToString(b)
}

func (in *SubscriptionInput) normalize() {
	in.Name = strings.TrimSpace(in.Name)
	in.Filter = strings.TrimSpace(in.Filter)
	in.Preset = strings.TrimSpace(in.Preset)
	if strings.TrimSpace(in.Transform) == "" {
		in.Transform = ""
	}
	in.Target.URL = strings.TrimSpace(in.Target.URL)
	in.Target.BotToken = strings.TrimSpace(in.Target.BotToken)
	in.Target.ChatID = strings.TrimSpace(in.Target.ChatID)
	in.Target.Method = strings.ToUpper(strings.TrimSpace(in.Target.Method))
	seen := map[string]bool{}
	types := in.EventTypes[:0:0]
	for _, t := range in.EventTypes {
		if t = strings.TrimSpace(t); t != "" && !seen[t] {
			seen[t] = true
			types = append(types, t)
		}
	}
	in.EventTypes = types
}

// validate checks everything but the target (validated after secrets are merged).
func (in *SubscriptionInput) validate() error {
	if in.Name == "" || len([]rune(in.Name)) > 128 {
		return validationErr("a name of 1 to 128 characters is required")
	}
	if len(in.EventTypes) == 0 {
		return validationErr("choose at least one event type")
	}
	for _, t := range in.EventTypes {
		if !IsEventType(t) {
			return validationErr("unknown event type %q", t)
		}
	}
	if !slices.Contains(transform.PresetIDs, in.Preset) {
		return validationErr("unknown destination %q (one of %s)", in.Preset, strings.Join(transform.PresetIDs, ", "))
	}
	if err := filter.Validate(in.Filter); err != nil {
		return validationErr("%v", err)
	}
	if in.Transform != "" {
		if err := transform.Validate(in.Transform); err != nil {
			return validationErr("%v", err)
		}
	}
	return nil
}

func toSend(t Target, preset string) send.Target {
	st := send.Target{URL: t.URL, Method: t.Method, Headers: t.Headers, BotToken: t.BotToken, ChatID: t.ChatID}
	// keep only the fields the preset uses
	switch preset {
	case PresetTelegram:
		st.URL, st.Method, st.Headers = "", "", nil
	case PresetGeneric:
		st.BotToken, st.ChatID = "", ""
	default:
		st.Method, st.Headers, st.BotToken, st.ChatID = "", nil, "", ""
	}
	return st
}

// maskTarget is a target's view.
func maskTarget(preset string, t send.Target) Target {
	v := Target{Method: t.Method, ChatID: t.ChatID}
	switch preset {
	case PresetGeneric:
		v.URL = maskQuery(t.URL)
	case PresetTelegram:
	default:
		v.URL = maskPath(t.URL)
	}
	if t.BotToken != "" {
		id, _, _ := strings.Cut(t.BotToken, ":")
		v.BotToken = id + ":" + Masked
	}
	if len(t.Headers) > 0 {
		v.Headers = make(map[string]string, len(t.Headers))
		for k := range t.Headers {
			v.Headers[k] = Masked
		}
	}
	return v
}

// maskPath hides a chat-tool webhook URL's path (it is the credential): https://hooks.slack.com/…/x1Yz
func maskPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return Masked
	}
	tail := ""
	if p := strings.TrimRight(u.Path, "/"); len(p) > 8 {
		tail = p[len(p)-4:]
	}
	return u.Scheme + "://" + u.Host + "/…" + tail
}

// maskQuery hides a generic URL's query values (tokens are often passed there).
func maskQuery(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return Masked
	}
	if u.RawQuery == "" {
		return raw
	}
	q := u.Query()
	parts := make([]string, 0, len(q))
	for k := range q {
		parts = append(parts, url.QueryEscape(k)+"="+Masked)
	}
	slices.Sort(parts)
	u.RawQuery = ""
	return u.String() + "?" + strings.Join(parts, "&")
}

// mergeSecrets keeps stored secrets where the input sends a masked value back (or leaves it empty).
func mergeSecrets(preset string, in Target, old send.Target, oldPreset string) Target {
	view := maskTarget(oldPreset, old)
	if in.URL == "" || in.URL == view.URL {
		in.URL = old.URL
	}
	if in.BotToken == "" || in.BotToken == view.BotToken || strings.HasSuffix(in.BotToken, ":"+Masked) {
		in.BotToken = old.BotToken
	}
	for k, v := range in.Headers {
		if v == Masked {
			if ov, ok := old.Headers[k]; ok {
				in.Headers[k] = ov
			} else {
				delete(in.Headers, k)
			}
		}
	}
	return in
}

func view(s *store.Subscription) Subscription {
	status := "active"
	switch {
	case !s.Enabled:
		status = "disabled"
	case s.ConsecutiveFailures > 0:
		status = "failing"
	}
	return Subscription{
		ID: s.ID.String(), Name: s.Name, Enabled: s.Enabled, Status: status, DisabledReason: s.DisabledReason,
		EventTypes: s.EventTypes, Filter: s.Filter, Preset: s.Preset, Transform: s.Transform,
		Target: maskTarget(s.Preset, s.Target), ConsecutiveFailures: s.ConsecutiveFailures, FailingSince: s.FailingSince,
		CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
}

// CreateSubscription validates and saves a new subscription. The view carries the signing secret, once.
func CreateSubscription(ctx context.Context, orgID uuid.UUID, createdBy *uuid.UUID, in SubscriptionInput) (*Subscription, error) {
	in.normalize()
	if err := in.validate(); err != nil {
		return nil, err
	}
	target := toSend(in.Target, in.Preset)
	if err := target.Validate(in.Preset); err != nil {
		return nil, validationErr("%v", err)
	}
	s := &store.Subscription{
		OrgID: orgID, Name: in.Name, Enabled: in.Enabled == nil || *in.Enabled, EventTypes: in.EventTypes,
		Filter: in.Filter, Preset: in.Preset, Transform: in.Transform, Target: target, Secret: newSecret(), CreatedBy: createdBy,
	}
	if err := store.CreateSubscription(ctx, s); err != nil {
		return nil, err
	}
	v := view(s)
	v.Secret = s.Secret
	return &v, nil
}

// UpdateSubscription replaces a subscription's settings. Masked secrets in the input keep their stored
// values. Re-enabling a subscription clears its failure streak.
func UpdateSubscription(ctx context.Context, orgID, id uuid.UUID, in SubscriptionInput) (*Subscription, error) {
	old, err := store.GetSubscription(ctx, &orgID, id)
	if err != nil {
		return nil, err
	}
	in.normalize()
	if err := in.validate(); err != nil {
		return nil, err
	}
	target := toSend(mergeSecrets(in.Preset, in.Target, old.Target, old.Preset), in.Preset)
	if err := target.Validate(in.Preset); err != nil {
		return nil, validationErr("%v", err)
	}
	s := *old
	s.Name, s.EventTypes, s.Filter, s.Preset, s.Transform, s.Target = in.Name, in.EventTypes, in.Filter, in.Preset, in.Transform, target
	s.Enabled = in.Enabled == nil || *in.Enabled
	if err := store.UpdateSubscription(ctx, &s); err != nil {
		return nil, err
	}
	v := view(&s)
	return &v, nil
}

// GetSubscription returns one subscription of an organization.
func GetSubscription(ctx context.Context, orgID, id uuid.UUID) (*Subscription, error) {
	s, err := store.GetSubscription(ctx, &orgID, id)
	if err != nil {
		return nil, err
	}
	v := view(s)
	return &v, nil
}

// ListSubscriptions returns an organization's subscriptions.
func ListSubscriptions(ctx context.Context, orgID uuid.UUID) ([]Subscription, error) {
	subs, err := store.ListSubscriptions(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make([]Subscription, len(subs))
	for i := range subs {
		out[i] = view(&subs[i])
	}
	return out, nil
}

// DeleteSubscription deletes a subscription and its delivery log.
func DeleteSubscription(ctx context.Context, orgID, id uuid.UUID) error {
	return store.DeleteSubscription(ctx, orgID, id)
}

// CountSubscriptions counts an organization's subscriptions (for the plan's limit).
func CountSubscriptions(ctx context.Context, orgID uuid.UUID) (int, error) {
	return store.CountSubscriptions(ctx, orgID)
}

// RotateSecret gives a subscription a new signing secret and returns it (the old one stops working at once).
func RotateSecret(ctx context.Context, orgID, id uuid.UUID) (string, error) {
	secret := newSecret()
	if err := store.SetSecret(ctx, orgID, id, secret); err != nil {
		return "", err
	}
	return secret, nil
}

// Pending counts an organization's events waiting to be dispatched (clicks waiting for their batch
// included), per type.
func Pending(ctx context.Context, orgID uuid.UUID) (map[string]int, error) {
	return store.PendingByType(ctx, orgID)
}

// DeleteOrg removes an organization's subscriptions, pending events and delivery log (it was deleted).
func DeleteOrg(ctx context.Context, orgID uuid.UUID) error {
	return store.DeleteOrg(ctx, orgID)
}

// ---- deliveries -------------------------------------------------------------------------------------

// Delivery is the API view of a delivery (the log).
type Delivery struct {
	ID              string          `json:"id"`
	SubscriptionID  string          `json:"subscriptionId,omitempty"`
	EventID         string          `json:"eventId"`
	EventType       string          `json:"eventType"`
	EventCount      int             `json:"eventCount"`
	Status          string          `json:"status"` // pending | succeeded | failed | cancelled
	Attempts        int             `json:"attempts"`
	NextAttemptAt   *time.Time      `json:"nextAttemptAt,omitempty"` // pending only
	LastStatusCode  *int            `json:"lastStatusCode,omitempty"`
	LastError       string          `json:"lastError,omitempty"`
	ResponseExcerpt string          `json:"responseExcerpt,omitempty"`
	DurationMS      *int            `json:"durationMs,omitempty"`
	DeliveredAt     *time.Time      `json:"deliveredAt,omitempty"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
	Event           json.RawMessage `json:"event,omitempty"` // the envelope (single delivery view only)
}

func deliveryView(d *store.Delivery, withEvent bool) Delivery {
	v := Delivery{
		ID: d.ID.String(), EventID: d.EventID.String(), EventType: d.EventType, EventCount: d.EventCount, Status: d.Status,
		Attempts: d.Attempts, LastStatusCode: d.LastStatusCode, LastError: d.LastError, ResponseExcerpt: d.ResponseExcerpt,
		DurationMS: d.DurationMS, DeliveredAt: d.DeliveredAt, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if d.SubscriptionID != nil {
		v.SubscriptionID = d.SubscriptionID.String()
	}
	if d.Status == store.StatusPending {
		t := d.NextAttemptAt
		v.NextAttemptAt = &t
	}
	if withEvent {
		v.Event = d.Payload
	}
	return v
}

// ListDeliveries returns a subscription's delivery log, newest first. status "" = all; before pages.
func ListDeliveries(ctx context.Context, orgID, subID uuid.UUID, status string, before *time.Time, limit int) ([]Delivery, error) {
	if _, err := store.GetSubscription(ctx, &orgID, subID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	switch status {
	case "", store.StatusPending, store.StatusSucceeded, store.StatusFailed, store.StatusCancelled:
	default:
		return nil, validationErr("unknown status %q", status)
	}
	ds, err := store.ListDeliveries(ctx, orgID, subID, status, before, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Delivery, len(ds))
	for i := range ds {
		out[i] = deliveryView(&ds[i], false)
	}
	return out, nil
}

// GetDelivery returns one delivery with the event it carried.
func GetDelivery(ctx context.Context, orgID, id uuid.UUID) (*Delivery, error) {
	d, err := store.GetDelivery(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	v := deliveryView(d, true)
	return &v, nil
}

// RetryDelivery sends a finished (failed, cancelled or even succeeded) delivery again, with a fresh
// attempt budget; the worker picks it up within seconds.
func RetryDelivery(ctx context.Context, orgID, id uuid.UUID) (*Delivery, error) {
	if err := store.Requeue(ctx, orgID, id, time.Now()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: no finished delivery %s", service.ErrNotFound, id)
		}
		return nil, err
	}
	return GetDelivery(ctx, orgID, id)
}

// RelayState is the state of a page form relay's delivery.
type RelayState struct {
	Status     string `json:"status"`
	Attempts   int    `json:"attempts"`
	LastError  string `json:"lastError,omitempty"`
	StatusCode *int   `json:"statusCode,omitempty"`
}

// RelayStatus returns the relay delivery state per event id (events without a relay are absent).
func RelayStatus(ctx context.Context, orgID uuid.UUID, eventIDs []uuid.UUID) (map[string]RelayState, error) {
	m, err := store.RelayStatus(ctx, orgID, eventIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]RelayState, len(m))
	for id, s := range m {
		out[id.String()] = RelayState{Status: s.Status, Attempts: s.Attempts, LastError: s.LastError, StatusCode: s.StatusCode}
	}
	return out, nil
}

// SendTest delivers a notification.test event to a subscription now (once, no retries) and returns the
// logged delivery.
func SendTest(ctx context.Context, orgID, id uuid.UUID) (*Delivery, error) {
	s, err := store.GetSubscription(ctx, &orgID, id)
	if err != nil {
		return nil, err
	}
	e, err := NewEvent(TypeTest, orgID, "/notifications/subscriptions/"+id.String(), TestData{
		Message:      "If you can read this, notifications from lnk.by reach this destination.",
		Subscription: s.Name,
	})
	if err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(e)
	w := sharedWorker()
	now := time.Now()
	d := store.Delivery{OrgID: orgID, SubscriptionID: &s.ID, EventID: uuid.FromStringOrNil(e.ID), EventType: TypeTest, Payload: payload,
		NextAttemptAt: now.Add(w.Config().Lease)} // leased: the background worker leaves it alone
	if err := store.InsertDeliveryNow(ctx, &d); err != nil {
		return nil, err
	}
	if _, err := w.Attempt(ctx, d); err != nil {
		return nil, err
	}
	return GetDelivery(ctx, orgID, d.ID)
}

// ---- presets, samples, preview -------------------------------------------------------------------

// Preset describes a destination for the UI.
type Preset struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Fields   []string `json:"fields"`   // target fields it needs
	Template string   `json:"template"` // its jq program ("customize" starts from it)
}

var presetInfo = map[string]Preset{
	PresetSlack:    {Name: "Slack", Fields: []string{"url"}},
	PresetTeams:    {Name: "Microsoft Teams", Fields: []string{"url"}},
	PresetTelegram: {Name: "Telegram", Fields: []string{"botToken", "chatId"}},
	PresetDiscord:  {Name: "Discord", Fields: []string{"url"}},
	PresetGeneric:  {Name: "Webhook", Fields: []string{"url", "method", "headers"}},
}

// Presets lists the destinations.
func Presets() []Preset {
	out := make([]Preset, 0, len(transform.PresetIDs))
	for _, id := range transform.PresetIDs {
		p := presetInfo[id]
		p.ID, p.Template = id, transform.Template(id)
		out = append(out, p)
	}
	return out
}

// Prelude is the jq helper library every transform can use.
func Prelude() string { return transform.Prelude() }

// EventTypeInfo describes an event type for the UI and docs.
type EventTypeInfo struct {
	Type   string          `json:"type"`
	Sample json.RawMessage `json:"sample"`
}

// EventTypeInfos lists the event types with a sample envelope each.
func EventTypeInfos() []EventTypeInfo {
	out := make([]EventTypeInfo, 0, len(EventTypes))
	for _, t := range EventTypes {
		out = append(out, EventTypeInfo{Type: t, Sample: samples.Event(t)})
	}
	return out
}

// SampleEvent returns the sample envelope of a type (nil when unknown).
func SampleEvent(eventType string) json.RawMessage { return samples.Event(eventType) }

// PreviewInput asks how an event would be delivered.
type PreviewInput struct {
	EventType string          `json:"eventType"`
	Event     json.RawMessage `json:"event,omitempty"` // default: the type's sample
	Preset    string          `json:"preset"`
	Transform string          `json:"transform"` // "" = the preset's template
	Filter    string          `json:"filter"`
	Target    Target          `json:"target"`
}

// PreviewResult is what would be sent.
type PreviewResult struct {
	Matches bool              `json:"matches"` // the filter lets the event through
	Output  json.RawMessage   `json:"output,omitempty"`
	Error   string            `json:"error,omitempty"` // a filter or transform error
	Method  string            `json:"method,omitempty"`
	URL     string            `json:"url,omitempty"` // masked
	Headers map[string]string `json:"headers,omitempty"`
}

var safeHeaders = map[string]bool{"Content-Type": true, "User-Agent": true, send.HeaderEvent: true, send.HeaderEventType: true, send.HeaderDelivery: true}

// Preview runs the filter and the transform on a sample (or given) event, server-side, and returns the
// request that would be sent. Secrets in the target are masked in the result.
func Preview(ctx context.Context, in PreviewInput) (*PreviewResult, error) {
	if !slices.Contains(transform.PresetIDs, in.Preset) {
		return nil, validationErr("unknown destination %q", in.Preset)
	}
	ev := []byte(in.Event)
	if len(ev) == 0 {
		if ev = samples.Event(in.EventType); ev == nil {
			return nil, validationErr("unknown event type %q", in.EventType)
		}
	}
	if !json.Valid(ev) {
		return nil, validationErr("the event is not valid JSON")
	}
	res := &PreviewResult{}
	ok, err := filter.Match(ctx, in.Filter, filterSubject(ev))
	if err != nil {
		res.Error = "filter: " + err.Error()
		return res, nil
	}
	res.Matches = ok
	src := worker.TransformOf(in.Preset, strings.TrimSpace(in.Transform))
	vars := transform.Vars{Target: map[string]any{"chatId": in.Target.ChatID, "method": in.Target.Method}, Subscription: map[string]any{"id": "", "name": "Preview"}}
	out, err := transform.Run(ctx, src, ev, vars)
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}
	res.Output = out
	target := toSend(in.Target, in.Preset)
	if in.Preset == PresetTelegram && target.BotToken == "" {
		target.BotToken = "<bot-token>"
	}
	req, err := send.Build(in.Preset, target, out, send.Meta{EventID: "<event id>", EventType: in.EventType, DeliveryID: "<delivery id>", Secret: "preview"}, time.Now())
	if err == nil {
		res.Method = req.Method
		res.URL = maskTarget(in.Preset, send.Target{URL: req.URL}).URL
		if in.Preset == PresetTelegram {
			res.URL = send.MaskURL(req.URL)
		}
		res.Headers = map[string]string{}
		for k := range req.Header {
			v := req.Header.Get(k)
			if !safeHeaders[k] {
				v = Masked
			}
			res.Headers[k] = v
		}
	}
	return res, nil
}

// filterSubject is what a filter sees of ev: itself, except for a batch of clicks, where (as in the
// worker) the filter is applied to each click as a single-click event, here the first.
func filterSubject(ev []byte) []byte {
	var env map[string]json.RawMessage
	if json.Unmarshal(ev, &env) != nil || string(env["type"]) != `"`+TypeLinkClicked+`"` {
		return ev
	}
	var batch struct {
		Clicks []json.RawMessage `json:"clicks"`
	}
	if json.Unmarshal(env["data"], &batch) != nil || len(batch.Clicks) == 0 {
		return ev
	}
	env["data"] = batch.Clicks[0]
	out, err := json.Marshal(env)
	if err != nil {
		return ev
	}
	return out
}
