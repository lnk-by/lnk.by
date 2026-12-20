// Package transform turns an event envelope into a request body with jq (gojq), sandboxed: no
// environment ($ENV is empty), no input/inputs, no modules, no I/O, a time limit and an output size
// limit. Every program gets the prelude's helpers (presets/prelude.jq) and the variables $target
// (the subscription's non-secret target fields, e.g. chatId) and $subscription ({id, name}).
package transform

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/itchyny/gojq"
)

// Limits.
const (
	MaxSourceLength = 20_000          // characters of a custom transform
	MaxOutputBytes  = 256 << 10       // JSON size of the result
	Timeout         = 2 * time.Second // per run
)

// Presets are the built-in destinations, each with its jq template.
const (
	PresetGeneric  = "generic"
	PresetSlack    = "slack"
	PresetDiscord  = "discord"
	PresetTeams    = "teams"
	PresetTelegram = "telegram"
)

// PresetIDs in display order.
var PresetIDs = []string{PresetSlack, PresetTeams, PresetTelegram, PresetDiscord, PresetGeneric}

//go:embed presets/*.jq
var presetFS embed.FS

// Template returns a preset's jq template (what "customize" copies), or "" for an unknown preset.
func Template(preset string) string {
	b, err := presetFS.ReadFile("presets/" + preset + ".jq")
	if err != nil || preset == "prelude" {
		return ""
	}
	return string(b)
}

// Prelude is the helper library every program can use.
func Prelude() string {
	b, _ := presetFS.ReadFile("presets/prelude.jq")
	return string(b)
}

// Vars are a run's variables.
type Vars struct {
	Target       map[string]any // $target
	Subscription map[string]any // $subscription
}

var variableNames = []string{"$target", "$subscription"}

var (
	mu    sync.Mutex
	cache = map[string]*gojq.Code{}
)

// Compile parses and compiles a program (prelude + src), cached by source.
func Compile(src string) (*gojq.Code, error) {
	if strings.TrimSpace(src) == "" {
		return nil, errors.New("transform is empty")
	}
	if len(src) > MaxSourceLength {
		return nil, fmt.Errorf("transform is longer than %d characters", MaxSourceLength)
	}
	mu.Lock()
	code, ok := cache[src]
	mu.Unlock()
	if ok {
		return code, nil
	}
	q, err := gojq.Parse(Prelude() + "\n" + src)
	if err != nil {
		return nil, fmt.Errorf("invalid jq: %w", err)
	}
	code, err = gojq.Compile(q,
		gojq.WithVariables(variableNames),
		gojq.WithEnvironLoader(func() []string { return nil }), // $ENV / env are empty: never the server's environment
	)
	if err != nil {
		return nil, fmt.Errorf("invalid jq: %w", err)
	}
	mu.Lock()
	if len(cache) > 1000 {
		cache = map[string]*gojq.Code{}
	}
	cache[src] = code
	mu.Unlock()
	return code, nil
}

// Validate compiles a custom transform (on save).
func Validate(src string) error {
	_, err := Compile(src)
	return err
}

// Run applies src to the envelope and returns its first output as JSON. A program that yields
// nothing, fails, runs longer than Timeout or yields more than MaxOutputBytes is an error.
func Run(ctx context.Context, src string, envelope []byte, vars Vars) ([]byte, error) {
	code, err := Compile(src)
	if err != nil {
		return nil, err
	}
	var input any
	if err := json.Unmarshal(envelope, &input); err != nil {
		return nil, fmt.Errorf("event is not JSON: %w", err)
	}
	target, sub := vars.Target, vars.Subscription
	if target == nil {
		target = map[string]any{}
	}
	if sub == nil {
		sub = map[string]any{}
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	iter := code.RunWithContext(ctx, input, target, sub)
	v, ok := iter.Next()
	if !ok {
		return nil, errors.New("transform produced no output")
	}
	if err, isErr := v.(error); isErr {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("transform took longer than %s", Timeout)
		}
		var halt *gojq.HaltError
		if errors.As(err, &halt) && halt.Value() == nil {
			return nil, errors.New("transform halted without output")
		}
		return nil, fmt.Errorf("transform failed: %w", err)
	}
	out, err := marshal(v)
	if err != nil {
		return nil, fmt.Errorf("transform output is not JSON: %w", err)
	}
	if len(out) > MaxOutputBytes {
		return nil, fmt.Errorf("transform output is larger than %d bytes", MaxOutputBytes)
	}
	return out, nil
}

// marshal encodes without HTML escaping (<, >, & stay as they are, as receivers expect).
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
