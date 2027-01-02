package transform

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lnk.by/shared/service/notify/internal/samples"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var eventTypes = []string{"form.submitted", "link.created", "link.updated", "link.deleted", "link.limit_reached", "link.clicked", "link.down", "link.recovered", "system.alert", "request.created", "request.commented", "request.decided", "org.activity", "notification.test"}

var vars = Vars{Target: map[string]any{"chatId": "-1001234567890"}, Subscription: map[string]any{"id": "s1", "name": "Sales team"}}

// TestPresetsGolden runs every preset over the sample of every event type and compares the output with
// testdata/golden/<preset>/<type>.json (go test ./... -run Golden -update rewrites them).
func TestPresetsGolden(t *testing.T) {
	for _, preset := range PresetIDs {
		for _, typ := range eventTypes {
			t.Run(preset+"/"+typ, func(t *testing.T) {
				out, err := Run(context.Background(), Template(preset), samples.Event(typ), vars)
				require.NoError(t, err)
				var pretty bytes.Buffer
				require.NoError(t, json.Indent(&pretty, out, "", "  "))
				pretty.WriteString("\n")
				path := filepath.Join("testdata", "golden", preset, typ+".json")
				if *update {
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
					require.NoError(t, os.WriteFile(path, pretty.Bytes(), 0o644))
				}
				want, err := os.ReadFile(path)
				require.NoError(t, err, "missing golden file; run with -update")
				assert.Equal(t, string(want), pretty.String())
			})
		}
	}
}

func TestGenericIsTheEnvelope(t *testing.T) {
	ev := samples.Event("link.created")
	out, err := Run(context.Background(), Template(PresetGeneric), ev, Vars{})
	require.NoError(t, err)
	assert.JSONEq(t, string(ev), string(out))
}

func TestTelegramEscapesHTML(t *testing.T) {
	out, err := Run(context.Background(), Template(PresetTelegram), samples.Event("form.submitted"), vars)
	require.NoError(t, err)
	var msg struct {
		ChatID    string `json:"chat_id"`
		ParseMode string `json:"parse_mode"`
		Text      string `json:"text"`
	}
	require.NoError(t, json.Unmarshal(out, &msg))
	assert.Equal(t, "-1001234567890", msg.ChatID)
	assert.Equal(t, "HTML", msg.ParseMode)
	assert.Contains(t, msg.Text, "Ada &lt;Lovelace&gt; &amp; Co")
	assert.Contains(t, msg.Text, "Please call me &quot;soon&quot;")
	assert.NotContains(t, msg.Text, "<Lovelace>")
	assert.Contains(t, msg.Text, "<b>email</b>: ada@example.com")

	// a huge submission is cut at a whole line, under Telegram's limit
	big := map[string]any{}
	for i := 0; i < 50; i++ {
		big[strings.Repeat("f", 3)+string(rune('a'+i%26))+string(rune('a'+i/26))] = strings.Repeat("<x>", 300)
	}
	ev := map[string]any{"id": "x", "type": "form.submitted", "time": "2026-12-20T00:00:00Z", "data": map[string]any{"page": map[string]any{"name": "P"}, "submission": map[string]any{"fields": big}}}
	raw, _ := json.Marshal(ev)
	out, err = Run(context.Background(), Template(PresetTelegram), raw, vars)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(out, &msg))
	assert.LessOrEqual(t, len([]rune(msg.Text)), 4096)
	assert.True(t, strings.HasSuffix(msg.Text, "…"))
	assert.Equal(t, strings.Count(msg.Text, "<b>"), strings.Count(msg.Text, "</b>"), "no tag is cut in half")
}

func TestSlackEscapes(t *testing.T) {
	out, err := Run(context.Background(), Template(PresetSlack), samples.Event("form.submitted"), vars)
	require.NoError(t, err)
	assert.Contains(t, string(out), `Ada &lt;Lovelace&gt; &amp; Co`)
}

func TestDiscordNeverPings(t *testing.T) {
	out, err := Run(context.Background(), Template(PresetDiscord), samples.Event("form.submitted"), vars)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"allowed_mentions":{"parse":[]}`)
}

func TestSandbox(t *testing.T) {
	ctx := context.Background()
	ev := samples.Event("notification.test")
	t.Setenv("LNKBY_SECRET_FOR_TEST", "s3cret")

	out, err := Run(ctx, `$ENV`, ev, Vars{})
	require.NoError(t, err)
	assert.Equal(t, "{}", string(out), "the environment is never visible")
	out, err = Run(ctx, `env`, ev, Vars{})
	require.NoError(t, err)
	assert.Equal(t, "{}", string(out))

	for _, src := range []string{`input`, `[inputs]`, `import "x" as x; .`, `include "x"; .`, `input_filename`} {
		_, err := Run(ctx, src, ev, Vars{})
		assert.Error(t, err, src)
	}

	// endless programs stop at the time limit
	_, err = Run(ctx, `[repeat(1)] | length`, ev, Vars{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "longer than")

	// output size limit
	_, err = Run(ctx, `[range(0; 100000) | "xxxxxxxxxx"]`, ev, Vars{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than")

	// no output, errors, invalid programs
	_, err = Run(ctx, `empty`, ev, Vars{})
	assert.Error(t, err)
	_, err = Run(ctx, `error("boom")`, ev, Vars{})
	assert.ErrorContains(t, err, "boom")
	assert.Error(t, Validate(`{`))
	assert.Error(t, Validate(``))
	assert.NoError(t, Validate(`{text: lnk_message.title}`), "the prelude is available to custom programs")
}

func TestCustomUsesVariables(t *testing.T) {
	out, err := Run(context.Background(), `{chat: $target.chatId, sub: $subscription.name, title: lnk_message.title}`, samples.Event("link.created"), vars)
	require.NoError(t, err)
	assert.JSONEq(t, `{"chat":"-1001234567890","sub":"Sales team","title":"Link https://lnk.by/spring created → https://example.com/sale?season=spring"}`, string(out))
}
