package shorturl

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/linkpassword"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/test/db"
)

// Setting and clearing a password in the same request is ambiguous and rejected.
func TestLinkPasswordSetAndClearRejected(t *testing.T) {
	u := &ShortURL{Target: "http://example.com", Password: linkPasswordPtr("letmein"), ClearPassword: true}
	assert.Error(t, u.Validate())

	u = &ShortURL{Target: "http://example.com", Password: linkPasswordPtr(""), ClearPassword: true}
	require.NoError(t, u.Validate(), "an empty password with clear is just a clear")
	assert.False(t, u.HasPassword)
	assert.True(t, u.PasswordChanged())
}

func TestLinkPasswordCheckPasswordAllowed(t *testing.T) {
	db.WithTable(t, "organization", func() {
		ctx := context.Background()

		// an ownerless link can't be protected
		assert.ErrorIs(t, CheckPasswordAllowed(ctx, nil), service.ErrForbidden)

		// an unknown org is an error, never "allowed"
		missing := uuid.Must(uuid.NewV4())
		assert.Error(t, CheckPasswordAllowed(ctx, &missing))

		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"Pw"}`))
		require.NoError(t, err)
		assert.ErrorIs(t, CheckPasswordAllowed(ctx, &org.ID), service.ErrForbidden, "the free plan has no link passwords")

		_, err = organization.SetPlan(ctx, org.ID, 1)
		require.NoError(t, err)
		assert.NoError(t, CheckPasswordAllowed(ctx, &org.ID))
	})
}

func TestLinkPasswordLock(t *testing.T) {
	db.WithTables(t, append([]string{"organization"}, statsTables...), func() {
		ctx := context.Background()

		_, err := PasswordLock(ctx, "nope")
		assert.ErrorIs(t, err, service.ErrNotFound)

		plain, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com"}`), nil, nil)
		require.NoError(t, err)
		lock, err := PasswordLock(ctx, plain.Key)
		require.NoError(t, err)
		assert.Equal(t, linkpassword.Lock{}, lock, "an unprotected link has no hash")

		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"Pw"}`))
		require.NoError(t, err)
		_, err = organization.SetPlan(ctx, org.ID, 1)
		require.NoError(t, err)
		locked, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com","password":"letmein"}`), &org.ID, nil)
		require.NoError(t, err)
		lock, err = PasswordLock(ctx, locked.Key)
		require.NoError(t, err)
		assert.True(t, linkpassword.Check(lock.Hash, "letmein"))
		assert.Equal(t, 0, lock.Version)
	})
}

func linkPasswordPtr(s string) *string { return &s }

// passwordPageId: omitted = unchanged (no SQL value), null = cleared, a UUID = set.
func TestPasswordPageRefJSON(t *testing.T) {
	id := uuid.Must(uuid.NewV4())
	for body, want := range map[string]*string{
		`{}`:                      nil,
		`{"passwordPageId":null}`: linkPasswordPtr(""),
		`{"passwordPageId":"` + id.String() + `"}`: linkPasswordPtr(id.String()),
	} {
		var u ShortURL
		require.NoError(t, json.Unmarshal([]byte(body), &u), body)
		assert.Equal(t, want, u.PasswordPageID.param(), body)
	}
	var u ShortURL
	assert.Error(t, json.Unmarshal([]byte(`{"passwordPageId":"nope"}`), &u))

	out, err := json.Marshal(&ShortURL{PasswordPageID: PageRef{ID: &id}})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"passwordPageId":"`+id.String()+`"`)
	out, err = json.Marshal(&ShortURL{})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"passwordPageId":null`)
}

// passwordRememberSeconds: omitted = unchanged (no SQL value), null = the default, a number = set;
// bounded to 0..365 days.
func TestPasswordRememberJSON(t *testing.T) {
	for body, want := range map[string]*string{
		`{}`:                                nil,
		`{"passwordRememberSeconds":null}`:  linkPasswordPtr(""),
		`{"passwordRememberSeconds":0}`:     linkPasswordPtr("0"),
		`{"passwordRememberSeconds":86400}`: linkPasswordPtr("86400"),
	} {
		var u ShortURL
		require.NoError(t, json.Unmarshal([]byte(body), &u), body)
		assert.Equal(t, want, u.PasswordRemember.param(), body)
	}
	for _, body := range []string{`{"passwordRememberSeconds":1.5}`, `{"passwordRememberSeconds":"1h"}`} {
		var u ShortURL
		assert.Error(t, json.Unmarshal([]byte(body), &u), body)
	}
	n := func(v int) *int { return &v }
	assert.NoError(t, (&ShortURL{Target: "http://a.example", PasswordRemember: SecondsRef{Secs: n(0)}}).Validate())
	assert.NoError(t, (&ShortURL{Target: "http://a.example", PasswordRemember: SecondsRef{Secs: n(31536000)}}).Validate())
	assert.ErrorIs(t, (&ShortURL{Target: "http://a.example", PasswordRemember: SecondsRef{Secs: n(-1)}}).Validate(), service.ErrValidation)
	assert.ErrorIs(t, (&ShortURL{Target: "http://a.example", PasswordRemember: SecondsRef{Secs: n(31536001)}}).Validate(), service.ErrValidation)

	out, err := json.Marshal(&ShortURL{PasswordRemember: SecondsRef{Secs: n(3600)}})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"passwordRememberSeconds":3600`)
	out, err = json.Marshal(&ShortURL{})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"passwordRememberSeconds":null`)
}

// PasswordLock carries the link's own unlock duration (nil = the platform default).
func TestLinkPasswordLockRemember(t *testing.T) {
	db.WithTables(t, append([]string{"organization"}, statsTables...), func() {
		ctx := context.Background()
		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"Pw"}`))
		require.NoError(t, err)
		_, err = organization.SetPlan(ctx, org.ID, 1)
		require.NoError(t, err)

		def, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com","password":"letmein"}`), &org.ID, nil)
		require.NoError(t, err)
		lock, err := PasswordLock(ctx, def.Key)
		require.NoError(t, err)
		assert.Nil(t, lock.Remember)

		every, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com","password":"letmein","passwordRememberSeconds":0}`), &org.ID, nil)
		require.NoError(t, err)
		lock, err = PasswordLock(ctx, every.Key)
		require.NoError(t, err)
		require.NotNil(t, lock.Remember)
		assert.Equal(t, time.Duration(0), *lock.Remember)

		_, err = CreateShortURL(ctx, []byte(`{"target":"http://example.com","password":"letmein","passwordRememberSeconds":-5}`), &org.ID, nil)
		assert.ErrorIs(t, err, service.ErrValidation)
	})
}
