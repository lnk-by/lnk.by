package landingpage

import "testing"

func TestPreviewContent(t *testing.T) {
	cases := []struct {
		name                     string
		page                     *LandingPage
		wantTitle, wantDesc, img string
	}{
		{
			name:      "visit-card joins title and company",
			page:      &LandingPage{Name: "Alice's card", Template: "visit-card", Configuration: Config{"name": "Alice Ng", "title": "CTO", "company": "Acme", "photo": "/landingpages/images/o/p.png"}},
			wantTitle: "Alice Ng", wantDesc: "CTO · Acme", img: "/landingpages/images/o/p.png",
		},
		{
			name:      "linkhub uses name/bio/avatar",
			page:      &LandingPage{Name: "Hub", Template: "linkhub", Configuration: Config{"name": "Me", "bio": "builder", "avatar": "/a.png"}},
			wantTitle: "Me", wantDesc: "builder", img: "/a.png",
		},
		{
			name:      "event joins date/location/description, no image",
			page:      &LandingPage{Name: "Launch", Template: "event", Configuration: Config{"title": "Launch Party", "date": "Jun 28", "location": "SF"}},
			wantTitle: "Launch Party", wantDesc: "Jun 28 · SF", img: "",
		},
		{
			name:      "landing uses headline/subtitle",
			page:      &LandingPage{Name: "Promo", Template: "landing", Configuration: Config{"headline": "Big Sale", "subtitle": "Today only"}},
			wantTitle: "Big Sale", wantDesc: "Today only", img: "",
		},
		{
			name:      "falls back to page name when the title field is empty",
			page:      &LandingPage{Name: "Fallback", Template: "landing", Configuration: Config{}},
			wantTitle: "Fallback", wantDesc: "", img: "",
		},
		{
			name:      "unknown template uses the page name",
			page:      &LandingPage{Name: "Mystery", Template: "weird", Configuration: Config{"x": "y"}},
			wantTitle: "Mystery", wantDesc: "", img: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			title, desc, img := PreviewContent(tc.page)
			if title != tc.wantTitle || desc != tc.wantDesc || img != tc.img {
				t.Errorf("got (%q, %q, %q), want (%q, %q, %q)", title, desc, img, tc.wantTitle, tc.wantDesc, tc.img)
			}
		})
	}
}
