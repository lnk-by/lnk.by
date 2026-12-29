package protection

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestValidation(t *testing.T) {
	ctx := context.Background()
	org, cust := seed(t, ctx)

	cases := []struct{ name, kind, value string }{
		{"blank value", KindShortcode, "   "},
		{"unknown kind", "brand", "acme"},
		{"empty kind", "", "acme"},
		{"domain without a label", KindDomain, "..com"},
		{"punctuation-only domain", KindDomain, "-"},
		{"punctuation-only short code", KindShortcode, "--"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Request(ctx, org, cust, c.kind, c.value)
			assert.ErrorIs(t, err, service.ErrValidation)
		})
	}
	n, err := CountForOrg(ctx, org)
	require.NoError(t, err)
	assert.Zero(t, n, "invalid requests must not be stored")
}

func TestListCountAndDeleteScoping(t *testing.T) {
	ctx := context.Background()
	o1, c1 := seed(t, ctx)
	o2, c2 := seed(t, ctx)

	e1, err := Request(ctx, o1, c1, KindShortcode, " MyCode ")
	require.NoError(t, err)
	assert.Equal(t, "mycode", e1.Value, "trimmed and lower-cased")
	e2, err := Request(ctx, o1, c1, KindDomain, "example-brand.com")
	require.NoError(t, err)
	e3, err := Request(ctx, o2, c2, KindShortcode, "theirs")
	require.NoError(t, err)

	n, err := CountForOrg(ctx, o1)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	mine, err := ListForOrg(ctx, o1)
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{e1.ID, e2.ID}, ids(mine))
	for _, e := range mine {
		assert.Equal(t, "T", e.OrganizationName, "list resolves the org name")
	}

	// Status filter: approve one, reject one.
	require.NoError(t, Approve(ctx, e1.ID, c1))
	require.NoError(t, Reject(ctx, e3.ID, c2, "no"))
	approved, err := ListByStatus(ctx, StatusApproved)
	require.NoError(t, err)
	assert.Contains(t, ids(approved), e1.ID)
	assert.NotContains(t, ids(approved), e2.ID)
	assert.NotContains(t, ids(approved), e3.ID)
	rejected, err := ListByStatus(ctx, StatusRejected)
	require.NoError(t, err)
	for _, e := range rejected {
		assert.Equal(t, StatusRejected, e.Status)
		if e.ID == e3.ID {
			assert.Equal(t, "no", e.ReviewNote)
		}
	}
	all, err := ListByStatus(ctx, "")
	require.NoError(t, err)
	assert.Subset(t, ids(all), []uuid.UUID{e1.ID, e2.ID, e3.ID}, "empty status = all")

	// Reviewing an already-reviewed entry is NotFound (only pending entries are reviewable).
	assert.ErrorIs(t, Reject(ctx, e1.ID, c1, ""), service.ErrNotFound)
	assert.ErrorIs(t, Approve(ctx, e3.ID, c2), service.ErrNotFound)
	assert.ErrorIs(t, Approve(ctx, uuid.Must(uuid.NewV4()), c1), service.ErrNotFound)

	// Org-scoped delete can't touch another org's entry.
	assert.ErrorIs(t, Delete(ctx, e3.ID, &o1), service.ErrNotFound)
	// Owner can delete their own; approved shortcode stops being enforced.
	_, protected, err := LookupShortcode(ctx, "MYCODE")
	require.NoError(t, err)
	assert.True(t, protected)
	require.NoError(t, Delete(ctx, e1.ID, &o1))
	_, protected, err = LookupShortcode(ctx, "mycode")
	require.NoError(t, err)
	assert.False(t, protected)
	// Superadmin (nil scope) can delete any org's entry; a second delete is NotFound.
	require.NoError(t, Delete(ctx, e3.ID, nil))
	assert.ErrorIs(t, Delete(ctx, e3.ID, nil), service.ErrNotFound)

	n, err = CountForOrg(ctx, o2)
	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestLookupShortcodeBlank(t *testing.T) {
	owner, protected, err := LookupShortcode(context.Background(), "   ")
	require.NoError(t, err)
	assert.False(t, protected)
	assert.Equal(t, uuid.Nil, owner)
}

func TestApprovedBrandsCacheInvalidatedOnDelete(t *testing.T) {
	ctx := context.Background()
	org, cust := seed(t, ctx)
	e, err := Request(ctx, org, cust, KindDomain, "cache-brand-example.com")
	require.NoError(t, err)
	require.NoError(t, Approve(ctx, e.ID, cust))
	assert.True(t, hasBrand(ctx, "cache-brand-example.com"))

	// Served from cache on a second call (same result).
	assert.True(t, hasBrand(ctx, "cache-brand-example.com"))

	require.NoError(t, Delete(ctx, e.ID, &org))
	assert.False(t, hasBrand(ctx, "cache-brand-example.com"), "delete must invalidate the brand cache")
}

func hasBrand(ctx context.Context, name string) bool {
	for _, b := range ApprovedBrands(ctx) {
		if b.Name == name {
			return b.Legit[name]
		}
	}
	return false
}

func ids(es []*Entry) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(es))
	for _, e := range es {
		out = append(out, e.ID)
	}
	return out
}
