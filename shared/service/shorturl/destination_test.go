package shorturl_test

import (
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/shorturl"
)

func TestDestination(t *testing.T) {
	// No landing page attached: a click resolves to the free-text target.
	u := &shorturl.ShortURL{Target: "https://example.com"}
	assert.Equal(t, "https://example.com", u.Destination())

	// With a landing page: resolves to the page's baked public path. This guards the path format
	// inlined in Destination() against landingpage.BakedPath — they must stay identical (the method
	// inlines it to keep the redirect lambda from importing the template-parsing landingpage pkg).
	id := uuid.Must(uuid.NewV4())
	withPage := &shorturl.ShortURL{Target: "https://example.com", LandingPageID: &id}
	assert.Equal(t, "/"+landingpage.BakedPath(id), withPage.Destination())
}
