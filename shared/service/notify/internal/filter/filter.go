// Package filter evaluates a subscription's CEL filter against an event envelope.
//
// Variables: event (the whole envelope as a map: id, type, specVersion, time, orgId, source, data) and
// data (shorthand for event.data). The expression must yield true/false; '' matches every event.
package filter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
)

// MaxLength caps a filter's source.
const MaxLength = 4000

// costLimit bounds the work one evaluation may do (comprehensions over big lists, string ops).
const costLimit = 1_000_000

var env = sync.OnceValues(func() (*cel.Env, error) {
	return cel.NewEnv(
		cel.Variable("event", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("data", cel.DynType),
	)
})

var (
	mu    sync.RWMutex
	cache = map[string]cel.Program{}
)

// Compile type-checks expr and returns a cached program; "" yields nil (match all).
func Compile(expr string) (cel.Program, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, nil
	}
	if len(expr) > MaxLength {
		return nil, fmt.Errorf("filter is longer than %d characters", MaxLength)
	}
	mu.RLock()
	prg, ok := cache[expr]
	mu.RUnlock()
	if ok {
		return prg, nil
	}
	e, err := env()
	if err != nil {
		return nil, fmt.Errorf("failed to build CEL env: %w", err)
	}
	ast, iss := e.Compile(expr)
	if iss != nil && iss.Err() != nil {
		return nil, fmt.Errorf("invalid filter: %w", iss.Err())
	}
	if t := ast.OutputType(); t != cel.BoolType && t != cel.DynType {
		return nil, fmt.Errorf("filter must evaluate to true/false, not %s", t)
	}
	prg, err = e.Program(ast, cel.CostLimit(costLimit), cel.InterruptCheckFrequency(100))
	if err != nil {
		return nil, fmt.Errorf("invalid filter: %w", err)
	}
	mu.Lock()
	if len(cache) > 10_000 { // filters change rarely; a crude bound keeps a flood of edits from growing it forever
		cache = map[string]cel.Program{}
	}
	cache[expr] = prg
	mu.Unlock()
	return prg, nil
}

// Validate type-checks a filter (on save).
func Validate(expr string) error {
	_, err := Compile(expr)
	return err
}

// Match evaluates expr against an envelope (JSON). An empty expr matches.
func Match(ctx context.Context, expr string, envelope []byte) (bool, error) {
	prg, err := Compile(expr)
	if err != nil || prg == nil {
		return prg == nil && err == nil, err
	}
	var ev map[string]any
	if err := json.Unmarshal(envelope, &ev); err != nil {
		return false, fmt.Errorf("event is not a JSON object: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	out, _, err := prg.ContextEval(ctx, map[string]any{"event": ev, "data": ev["data"]})
	if err != nil {
		return false, fmt.Errorf("filter failed: %w", err)
	}
	b, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("filter did not return true/false")
	}
	return b, nil
}
