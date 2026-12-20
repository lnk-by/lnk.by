package audit

import (
	"encoding/json"
	"reflect"
	"strings"
)

// Redaction. The audit log never holds secrets: passwords and their hashes, tokens (sessions, API tokens,
// invitation and reset tokens), webhook/notification secrets and headers, form submissions, session data.
// Diff applies a deny-list of field names (matched case-insensitively, ignoring _ and -, also as a suffix:
// "tokenHash", "webhookSecret", "X-Api-Key") plus whatever the caller marks with Secret or Omit.

// secretFields are recorded as "set / not set" only (Note "redacted").
var secretFields = []string{
	"password", "passwordhash", "pwhash", "secret", "clientsecret", "token", "accesstoken", "idtoken",
	"refreshtoken", "linktoken", "tokenhash", "apikey", "authorization", "cookie", "session", "sessionsecret",
	"privatekey", "signature", "code", "otp", "webhooksecret", "signingsecret", "credentials",
}

// omittedFields are recorded only as "changed" (Note "omitted"): bulky or possibly sensitive content.
var omittedFields = []string{"headers", "submission", "submissions", "answers", "formdata", "body", "payload"}

// noiseFields are bookkeeping that changes with every write; they are left out of diffs.
var noiseFields = []string{"createdat", "updatedat", "lastusedat"}

func normKey(k string) string {
	return strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(k))
}

func matches(list []string, key string) bool {
	k := normKey(key)
	for _, s := range list {
		if k == s || (len(s) > 4 && strings.HasSuffix(k, s)) {
			return true
		}
	}
	return false
}

// IsSecret reports whether a field name is on the secret deny-list.
func IsSecret(field string) bool { return matches(secretFields, field) }

// DiffOption marks fields of one Diff call.
type DiffOption func(*diffOpts)

type diffOpts struct {
	secret, omit, skip map[string]bool
}

// Secret records the fields as set / not set only.
func Secret(fields ...string) DiffOption {
	return func(o *diffOpts) {
		for _, f := range fields {
			o.secret[normKey(f)] = true
		}
	}
}

// Omit records only that the fields changed.
func Omit(fields ...string) DiffOption {
	return func(o *diffOpts) {
		for _, f := range fields {
			o.omit[normKey(f)] = true
		}
	}
}

// Skip leaves the fields out entirely.
func Skip(fields ...string) DiffOption {
	return func(o *diffOpts) {
		for _, f := range fields {
			o.skip[normKey(f)] = true
		}
	}
}

// maxValueLen caps a recorded string value.
const maxValueLen = 500

// Diff compares before and after (structs, maps or nil — compared as their JSON objects, top-level fields)
// and returns the changed fields. A nil before is a creation (every field's after); a nil after a deletion.
func Diff(before, after any, opts ...DiffOption) map[string]Change {
	o := diffOpts{secret: map[string]bool{}, omit: map[string]bool{}, skip: map[string]bool{"id": true}}
	for _, f := range opts {
		f(&o)
	}
	b, a := toMap(before), toMap(after)
	keys := map[string]bool{}
	for k := range b {
		keys[k] = true
	}
	for k := range a {
		keys[k] = true
	}
	out := map[string]Change{}
	for k := range keys {
		nk := normKey(k)
		if o.skip[nk] || matches(noiseFields, k) {
			continue
		}
		bv, inB := b[k]
		av, inA := a[k]
		if inB && inA && reflect.DeepEqual(bv, av) {
			continue
		}
		if before == nil && isEmpty(av) {
			continue // a creation lists the fields that were set
		}
		switch {
		case o.secret[nk] || IsSecret(k):
			bs, as := !isEmpty(bv), !isEmpty(av)
			if inB && inA && bs == as && !(bs && as) {
				continue
			}
			c := Change{Note: "redacted"}
			if before != nil {
				c.Before = bs
			}
			if after != nil {
				c.After = as
			}
			out[k] = c
		case o.omit[nk] || matches(omittedFields, k):
			out[k] = Change{Note: "omitted"}
		default:
			c := Change{}
			if before != nil {
				c.Before = trimValue(bv)
			}
			if after != nil {
				c.After = trimValue(av)
			}
			out[k] = c
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Fields records values as they are (an action's parameters rather than an object's before/after), with the
// same redaction as Diff.
func Fields(values map[string]any, opts ...DiffOption) map[string]Change {
	return Diff(nil, values, opts...)
}

// Redact returns a copy of a JSON-like value with every secret field replaced by "[redacted]" and every
// omitted field by "[omitted]" (recursively), for values recorded as a whole.
func Redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			switch {
			case IsSecret(k):
				out[k] = "[redacted]"
			case matches(omittedFields, k):
				out[k] = "[omitted]"
			default:
				out[k] = Redact(x)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = Redact(x)
		}
		return out
	default:
		return v
	}
}

func toMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	if rv := reflect.ValueOf(v); (rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Map) && rv.IsNil() {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func isEmpty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case bool:
		return !t
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

// trimValue caps long strings and redacts secrets nested inside objects and arrays.
func trimValue(v any) any {
	switch t := v.(type) {
	case string:
		if len(t) > maxValueLen {
			return clip(t, maxValueLen) + "…"
		}
		return t
	case map[string]any, []any:
		r := Redact(t)
		raw, _ := json.Marshal(r)
		if len(raw) > 4*maxValueLen {
			return "[" + "large value" + "]"
		}
		return r
	}
	return v
}
