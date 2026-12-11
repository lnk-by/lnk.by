package urlrisk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// webRiskEndpoint is Google Web Risk's Lookup (uris:search) API. Overridable for tests.
const webRiskEndpoint = "https://webrisk.googleapis.com/v1/uris:search"

// threatTypes we query for. SOCIAL_ENGINEERING is phishing.
var webRiskThreatTypes = []string{"MALWARE", "SOCIAL_ENGINEERING", "UNWANTED_SOFTWARE"}

// WebRisk is a reputation Detector backed by Google Web Risk (the commercially-licensed,
// paid API — unlike the free, non-commercial Safe Browsing API). It returns Malicious on a
// listed URI, Safe on a clean one (so the clean result is cached too), and an error on a
// network/HTTP failure (the checker then skips it rather than failing closed). It is URL-
// scoped — Web Risk verdicts are per-URI, not per-host.
type WebRisk struct {
	apiKey   string
	endpoint string
	client   *http.Client
}

// NewWebRiskFromEnv builds the detector from GOOGLE_WEB_RISK_API_KEY. The bool is false when
// no key is set (dev/test) so callers can omit the detector entirely.
func NewWebRiskFromEnv() (*WebRisk, bool) {
	key := strings.TrimSpace(os.Getenv("GOOGLE_WEB_RISK_API_KEY"))
	if key == "" {
		return nil, false
	}
	return &WebRisk{apiKey: key, endpoint: webRiskEndpoint, client: &http.Client{Timeout: 5 * time.Second}}, true
}

func (w *WebRisk) Name() string { return "webrisk" }

func (w *WebRisk) Check(ctx context.Context, u *url.URL) (Verdict, error) {
	q := url.Values{}
	q.Set("key", w.apiKey)
	q.Set("uri", u.String())
	for _, t := range webRiskThreatTypes {
		q.Add("threatTypes", t)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return Verdict{}, err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return Verdict{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Verdict{}, fmt.Errorf("web risk lookup: HTTP %d", resp.StatusCode)
	}

	// A clean URI returns {}. A listed one returns {"threat":{"threatTypes":[...]}}.
	var body struct {
		Threat *struct {
			ThreatTypes []string `json:"threatTypes"`
		} `json:"threat"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Verdict{}, err
	}

	if body.Threat != nil && len(body.Threat.ThreatTypes) > 0 {
		return Verdict{
			Risk:     Malicious,
			Scope:    ScopeURL,
			Detector: "webrisk",
			Reason:   webRiskReason(body.Threat.ThreatTypes),
		}, nil
	}
	return Verdict{Risk: Safe, Scope: ScopeURL, Detector: "webrisk", Reason: "checked against Google Web Risk"}, nil
}

func webRiskReason(types []string) string {
	for _, t := range types {
		switch t {
		case "SOCIAL_ENGINEERING":
			return "Google Web Risk lists this link as phishing / social engineering"
		case "MALWARE":
			return "Google Web Risk lists this link as malware"
		case "UNWANTED_SOFTWARE":
			return "Google Web Risk lists this link as unwanted software"
		}
	}
	return "Google Web Risk lists this link as a threat"
}
