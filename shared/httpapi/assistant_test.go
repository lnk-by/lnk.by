package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/assistant"
	testdb "github.com/lnk.by/shared/test/db"
)

// cannedModel answers every request with the same text; it never calls the API.
type cannedModel struct {
	mu    sync.Mutex
	calls int
}

func (m *cannedModel) New(context.Context, anthropic.MessageNewParams) (*anthropic.Message, error) {
	m.mu.Lock()
	m.calls++
	m.mu.Unlock()
	var msg anthropic.Message
	err := json.Unmarshal([]byte(`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","stop_reason":"end_turn",
		"content":[{"type":"text","text":"Open [Analytics](/analytics)."}],"usage":{"input_tokens":1,"output_tokens":1}}`), &msg)
	return &msg, err
}

var assistantTables = []string{"customer", "organization", "membership", "platform_role", "platform_setting", "assistant_usage", "entitlement_grant"}

func TestAssistantRoutes(t *testing.T) {
	testdb.WithTables(t, assistantTables, func() {
		assistant.Use(nil, assistant.Settings{})
		t.Cleanup(func() { assistant.Use(nil, assistant.Settings{}) })
		alice := login(t, "alice@assistant.test")
		org := createOrg(t, alice, "Ask Co")

		// no API key: the usage says so and asking is 503; everything else works
		status, u := do(t, http.MethodGet, "/assistant/usage", alice, org, nil)
		require.Equal(t, http.StatusOK, status, u)
		assert.Equal(t, false, u["configured"])
		assert.Equal(t, false, u["available"])
		assert.Equal(t, float64(0), u["limit"], "Free: not on the plan")
		status, _ = do(t, http.MethodPost, "/assistant/ask", alice, org, map[string]any{"question": "How do I see analytics?"})
		assert.Equal(t, http.StatusServiceUnavailable, status)

		model := &cannedModel{}
		assistant.Use(model, assistant.Settings{MaxTokens: 512, MaxToolRounds: 2, Timeout: 5 * time.Second, RatePerMinute: 100})

		// Free plan: refused like other plan limits, without calling the model
		status, body := do(t, http.MethodPost, "/assistant/ask", alice, org, map[string]any{"question": "How do I see analytics?"})
		assert.Equal(t, http.StatusForbidden, status)
		assert.Contains(t, body["error"], "the AI assistant is not available on plan 0")
		assert.Equal(t, 0, model.calls)

		// Pro: 200 a month
		setPlan(t, org, 2)
		status, body = do(t, http.MethodPost, "/assistant/ask", alice, org, map[string]any{"question": "How do I see analytics?", "page": "/analytics",
			"history": []map[string]string{{"role": "user", "text": "hi"}, {"role": "assistant", "text": "hello"}}})
		require.Equal(t, http.StatusOK, status, body)
		assert.Equal(t, "Open [Analytics](/analytics).", body["answer"])
		assert.Equal(t, float64(1), body["used"])
		assert.Equal(t, float64(199), body["remaining"])
		status, u = do(t, http.MethodGet, "/assistant/usage", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, u["available"])
		assert.Equal(t, float64(1), u["used"])
		// the usage meters show it too
		_, usage := do(t, http.MethodGet, "/organizations/"+org+"/usage", alice, org, nil)
		assert.Equal(t, map[string]any{"used": float64(1), "plan": float64(200), "bonus": float64(0), "limit": float64(200)}, meterOf(t, usage, "assistantQuestionsMonthly"))

		// at the allowance: refused with the quota message the web turns into Upgrade / invite
		root := login(t, "root@test.io")
		status, g := do(t, http.MethodPost, "/organizations/"+org+"/grants", root, "", map[string]any{"feature": "assistant_questions_monthly", "delta": 5})
		require.Equal(t, http.StatusCreated, status, g)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/plan", root, "", map[string]int{"plan": 0})
		require.Equal(t, http.StatusOK, status)
		_, u = do(t, http.MethodGet, "/assistant/usage", alice, org, nil)
		assert.Equal(t, float64(5), u["limit"], "Free + a 5-question comp")
		assert.Equal(t, float64(5), u["bonus"])
		for range 4 {
			status, _ = do(t, http.MethodPost, "/assistant/ask", alice, org, map[string]any{"question": "q"})
			require.Equal(t, http.StatusOK, status)
		}
		status, body = do(t, http.MethodPost, "/assistant/ask", alice, org, map[string]any{"question": "q"})
		assert.Equal(t, http.StatusForbidden, status)
		assert.Contains(t, body["error"], "assistant question quota of 5 reached")

		// bad input
		status, _ = do(t, http.MethodPost, "/assistant/ask", alice, org, map[string]any{"question": ""})
		assert.Equal(t, http.StatusBadRequest, status)

		// another organization's member can't ask on this one's allowance; anonymous can't ask
		bob := login(t, "bob@assistant.test")
		bobOrg := createOrg(t, bob, "Bob Co")
		status, _ = do(t, http.MethodPost, "/assistant/ask", bob, org, map[string]any{"question": "q"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/assistant/usage", bob, bobOrg, nil)
		assert.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/assistant/ask", "", "", map[string]any{"question": "q"})
		assert.Equal(t, http.StatusUnauthorized, status)

		// the superadmin overview
		status, p := do(t, http.MethodGet, "/admin/assistant-usage", root, "", nil)
		require.Equal(t, http.StatusOK, status, p)
		assert.Equal(t, float64(5), p["questions"])
		assert.Equal(t, true, p["configured"])
		status, _ = do(t, http.MethodGet, "/admin/assistant-usage", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
	})
}
