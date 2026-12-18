package logincode

import (
	"context"
	"os"
	"testing"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// captureChannel records the code instead of sending it.
type captureChannel struct{ code string }

func (c *captureChannel) Name() string                                 { return ChannelEmail }
func (c *captureChannel) Send(_ context.Context, _, code string) error { c.code = code; return nil }

func wrongCode(code string) string {
	if code == "000000" {
		return "111111"
	}
	return "000000"
}

func TestRequestVerifySingleUse(t *testing.T) {
	testdb.WithTables(t, []string{"login_code"}, func() {
		ctx := context.Background()
		ch := &captureChannel{}
		require.NoError(t, Request(ctx, ch, "User@Example.com"))
		require.Len(t, ch.code, 6)

		// Wrong code → false.
		ok, err := Verify(ctx, ChannelEmail, "user@example.com", wrongCode(ch.code))
		require.NoError(t, err)
		assert.False(t, ok)

		// Right code (destination is case-insensitive) → true.
		ok, err = Verify(ctx, ChannelEmail, "USER@example.com", ch.code)
		require.NoError(t, err)
		assert.True(t, ok)

		// Single-use: the same code no longer works.
		ok, _ = Verify(ctx, ChannelEmail, "user@example.com", ch.code)
		assert.False(t, ok)

		// Unknown destination → false, no error.
		ok, _ = Verify(ctx, ChannelEmail, "nobody@example.com", "123456")
		assert.False(t, ok)
	})
}

func TestLockoutAfterMaxAttempts(t *testing.T) {
	testdb.WithTables(t, []string{"login_code"}, func() {
		ctx := context.Background()
		ch := &captureChannel{}
		require.NoError(t, Request(ctx, ch, "lock@example.com"))

		for i := 0; i < maxAttempts; i++ {
			ok, _ := Verify(ctx, ChannelEmail, "lock@example.com", wrongCode(ch.code))
			assert.False(t, ok)
		}
		// Burned by the attempt cap — even the correct code now fails.
		ok, _ := Verify(ctx, ChannelEmail, "lock@example.com", ch.code)
		assert.False(t, ok)
	})
}
