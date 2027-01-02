// Package samples holds a sample envelope per event type: for the live preview, test sends, the docs
// and the preset golden tests. They follow the public schema (notify.Event and its data types).
package samples

import "strings"

const orgID = "0193d6a4-1b2c-7d3e-8f40-5a6b7c8d9e0f"

var byType = map[string]string{
	"form.submitted": `{"id":"6f1c2a9e-4b7d-4c1e-9a3f-1e2d3c4b5a60","type":"form.submitted","specVersion":"1.0","time":"2026-12-20T14:03:05.120Z","orgId":"` + orgID + `","source":"/landingpages/2b7e1c4d-5a6f-4e3d-8c9b-0a1b2c3d4e5f",
"data":{"page":{"id":"2b7e1c4d-5a6f-4e3d-8c9b-0a1b2c3d4e5f","name":"Contact us","url":"https://lnk.by/landingpages/pages/2b7e1c4d-5a6f-4e3d-8c9b-0a1b2c3d4e5f.html"},
"submission":{"id":"9d8c7b6a-5f4e-4d3c-2b1a-0f9e8d7c6b5a","submittedAt":"2026-12-20T14:03:05.120Z","fields":{"name":"Ada <Lovelace> & Co","email":"ada@example.com","topics":["pricing","demo"],"message":"Please call me \"soon\""}}}}`,

	"link.created": `{"id":"1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d","type":"link.created","specVersion":"1.0","time":"2026-12-20T09:15:00Z","orgId":"` + orgID + `","source":"/shorturls/spring",
"data":{"link":{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale?season=spring","campaignId":"3c4d5e6f-7a8b-4c9d-8e0f-1a2b3c4d5e6f","campaignName":"Spring sale","totalLimit":1000},
"actor":{"id":"4d5e6f7a-8b9c-4d0e-9f1a-2b3c4d5e6f7a","email":"maria@example.com","name":"Maria"}}}`,

	"link.updated": `{"id":"2b3c4d5e-6f7a-4b8c-9d0e-1f2a3b4c5d6e","type":"link.updated","specVersion":"1.0","time":"2026-12-20T10:00:00Z","orgId":"` + orgID + `","source":"/shorturls/spring",
"data":{"link":{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale?season=summer"},
"previous":{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale?season=spring"},
"actor":{"id":"4d5e6f7a-8b9c-4d0e-9f1a-2b3c4d5e6f7a","email":"maria@example.com","name":"Maria"}}}`,

	"link.deleted": `{"id":"3c4d5e6f-7a8b-4c9d-8e0f-1a2b3c4d5e6f","type":"link.deleted","specVersion":"1.0","time":"2026-12-20T11:30:00Z","orgId":"` + orgID + `","source":"/shorturls/spring",
"data":{"link":{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale?season=summer"},
"actor":{"id":"4d5e6f7a-8b9c-4d0e-9f1a-2b3c4d5e6f7a","email":"maria@example.com","name":"Maria"}}}`,

	"link.limit_reached": `{"id":"4d5e6f7a-8b9c-4d0e-9f1a-2b3c4d5e6f70","type":"link.limit_reached","specVersion":"1.0","time":"2026-12-20T18:42:10Z","orgId":"` + orgID + `","source":"/shorturls/spring",
"data":{"link":{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale?season=summer"},"period":"day","bucket":"2026-12-20"}}`,

	"link.clicked": `{"id":"5e6f7a8b-9c0d-4e1f-8a2b-3c4d5e6f7a8b","type":"link.clicked","specVersion":"1.0","time":"2026-12-20T12:01:00Z","orgId":"` + orgID + `","source":"/shorturls",
"data":{"count":2,"clicks":[
{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale","time":"2026-12-20T12:00:03Z","country":"DE","device":"mobile","os":"ios","browser":"Safari","qr":"flyer","utmSource":"newsletter"},
{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale","time":"2026-12-20T12:00:41Z","country":"US","device":"desktop","os":"windows","browser":"Chrome","referrer":"news.ycombinator.com"}]}}`,

	"link.down": `{"id":"6a7b8c9d-0e1f-4a2b-9c3d-4e5f6a7b8c9d","type":"link.down","specVersion":"1.0","time":"2026-12-20T16:20:00Z","orgId":"` + orgID + `","source":"/shorturls/spring",
"data":{"link":{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale?season=summer"},"host":"example.com","status":"down","cause":"failing","httpStatus":503,"backup":"https://backup.example.net/sale"}}`,

	"link.recovered": `{"id":"7b8c9d0e-1f2a-4b3c-8d4e-5f6a7b8c9d0e","type":"link.recovered","specVersion":"1.0","time":"2026-12-20T16:45:00Z","orgId":"` + orgID + `","source":"/shorturls/spring",
"data":{"link":{"key":"spring","shortUrl":"https://lnk.by/spring","target":"https://example.com/sale?season=summer"},"host":"example.com","status":"up","httpStatus":200}}`,

	"system.alert": `{"id":"8b9c0d1e-2f3a-4b4c-9d5e-6f7a8b9c0d1e","type":"system.alert","specVersion":"1.0","time":"2026-12-20T13:00:00Z","orgId":"` + orgID + `","source":"/alerts/usage.full",
"data":{"alertId":"9c0d1e2f-3a4b-4c5d-8e6f-7a8b9c0d1e2f","key":"usage.full","subject":"maxShortURLs","severity":"problem","audience":"admins",
"title":"Short links: 25 of 25 used","body":"Creating more is refused until you upgrade or free some up.","link":"/plan","url":"https://app.lnk.by/plan",
"params":{"meter":"maxShortURLs","used":25,"limit":25}}}`,

	"request.created": `{"id":"c1d2e3f4-a5b6-4c7d-8e9f-0a1b2c3d4e5f","type":"request.created","specVersion":"1.0","time":"2026-12-20T15:00:00Z","orgId":"` + orgID + `","source":"/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60",
"data":{"request":{"id":"d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60","type":"more_capacity","status":"pending","title":"More short links: +100","link":"/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60","url":"https://app.lnk.by/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60"},
"actor":{"id":"4d5e6f7a-8b9c-4d0e-9f1a-2b3c4d5e6f7a","email":"maria@example.com","name":"Maria"},"comment":"The spring campaign needs another 100 links."}}`,

	"request.commented": `{"id":"e3f4a5b6-c7d8-4e9f-8a0b-1c2d3e4f5a6b","type":"request.commented","specVersion":"1.0","time":"2026-12-20T15:10:00Z","orgId":"` + orgID + `","source":"/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60",
"data":{"request":{"id":"d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60","type":"more_capacity","status":"pending","title":"More short links: +100","link":"/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60","url":"https://app.lnk.by/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60"},
"actor":{"id":"5e6f7a8b-9c0d-4e1f-8a2b-3c4d5e6f7a8c","email":"admin@example.com","name":"Alex"},"comment":"Would 50 do for now?"}}`,

	"request.decided": `{"id":"f4a5b6c7-d8e9-4f0a-9b1c-2d3e4f5a6b7c","type":"request.decided","specVersion":"1.0","time":"2026-12-20T15:20:00Z","orgId":"` + orgID + `","source":"/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60",
"data":{"request":{"id":"d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60","type":"more_capacity","status":"approved","title":"More short links: +100","link":"/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60","url":"https://app.lnk.by/requests/d2e3f4a5-b6c7-4d8e-9f0a-1b2c3d4e5f60"},
"actor":{"id":"5e6f7a8b-9c0d-4e1f-8a2b-3c4d5e6f7a8c","email":"admin@example.com","name":"Alex"},"comment":"Forwarded to lnk.by as a custom plan request."}}`,

	"org.activity": `{"id":"8b9c0d1e-2f3a-4b4c-9d5e-6f7a8b9c0d1e","type":"org.activity","specVersion":"1.0","time":"2026-12-20T16:20:00Z","orgId":"` + orgID + `","source":"/audit/0193d6a4-2c3d-7e4f-8a50-6b7c8d9e0f1a",
"data":{"action":"member.role_changed","result":"success","actorKind":"user","actor":{"id":"4d5e6f7a-8b9c-4d0e-9f1a-2b3c4d5e6f7a","email":"maria@example.com"},
"object":{"type":"member","id":"5e6f7a8b-9c0d-4e1f-8a2b-3c4d5e6f7a8b","label":"ada@example.com"},"changes":{"role":{"before":"member","after":"admin"}}}}`,

	"notification.test": `{"id":"7a8b9c0d-1e2f-4a3b-8c4d-5e6f7a8b9c0d","type":"notification.test","specVersion":"1.0","time":"2026-12-20T12:00:00Z","orgId":"` + orgID + `","source":"/notifications",
"data":{"message":"If you can read this, notifications from lnk.by reach this destination.","subscription":"Sales team"}}`,
}

// Event returns the sample envelope of an event type (nil when unknown).
func Event(eventType string) []byte {
	s, ok := byType[eventType]
	if !ok {
		return nil
	}
	return []byte(strings.ReplaceAll(s, "\n", ""))
}
