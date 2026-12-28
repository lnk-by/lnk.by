package linkpassword

import (
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
)

func TestUnlocked(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	hour := time.Hour
	zero := time.Duration(0)
	lock := Lock{Version: 3, Remember: &hour}
	fresh := Sign("k", 3, now.Add(hour)) // minted now, lives an hour

	assert.True(t, Unlocked("k", lock, fresh, "", now), "a valid cookie")
	assert.True(t, Unlocked("k", lock, "", fresh, now), "a fresh token in the address")
	assert.True(t, Unlocked("k", lock, "", fresh, now.Add(URLTokenTTL)), "the address token within URLTokenTTL")
	assert.False(t, Unlocked("k", lock, "", fresh, now.Add(URLTokenTTL+time.Second)), "a forwarded address stops working soon")
	assert.True(t, Unlocked("k", lock, fresh, "", now.Add(50*time.Minute)), "the cookie lasts the remember duration")
	assert.False(t, Unlocked("k", lock, "", "", now), "nothing")
	assert.False(t, Unlocked("other", lock, fresh, fresh, now), "another link's token")
	assert.False(t, Unlocked("k", Lock{Version: 4, Remember: &hour}, fresh, fresh, now), "the password changed")
	short := time.Minute
	assert.False(t, Unlocked("k", Lock{Version: 3, Remember: &short}, fresh, fresh, now), "a shorter remember applies at once")

	// a link that asks every time: no cookie, the 15-minute token in the address
	ask := Lock{Version: 3, Remember: &zero}
	tok := Sign("k", 3, now.Add(tokenOnlyTTL))
	assert.True(t, Unlocked("k", ask, "", tok, now))
	assert.False(t, Unlocked("k", ask, tok, "", now), "no cookie is accepted when the link asks every time")
	assert.False(t, Unlocked("k", ask, "", tok, now.Add(tokenOnlyTTL)))
}

func TestPageViewToken(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	id, other := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
	tok := SignPageView(id, now.Add(PageViewTTL))
	assert.True(t, VerifyPageView(tok, id, now))
	assert.False(t, VerifyPageView(tok, other, now), "another page")
	assert.False(t, VerifyPageView(tok, id, now.Add(PageViewTTL)), "expired")
	assert.False(t, VerifyPageView(tok+"x", id, now), "tampered")
	assert.False(t, VerifyPageView(Sign(id.String(), 0, now.Add(time.Hour)), id, now), "an unlock token is not a view token")
	assert.False(t, VerifyPageView("", id, now))
}
