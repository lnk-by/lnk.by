package referral

import (
	"sort"
	"strings"
	"time"

	"github.com/gofrs/uuid"
)

// Standing is one organization in a contest: its confirmed paying friends in the period and what decides
// ties. Rank is set by Rank.
type Standing struct {
	OrgID       uuid.UUID `json:"orgId"`
	Country     string    `json:"country"`     // frozen: the country of its first confirmed referral of the period
	Qualified   int       `json:"qualified"`   // confirmed paying friends
	AmountMinor int64     `json:"amountMinor"` // what they pay a month, in the contest currency only
	Mixed       bool      `json:"mixed"`       // some of them pay in another currency
	LastAt      time.Time `json:"lastAt"`      // when the last of them was confirmed
	Rank        int       `json:"rank"`
	Flags       []string  `json:"flags"`
	// paying countries of the friends (for the "friends elsewhere" flag); not serialized
	payingCountries []string
}

// Rank orders standings and assigns places (docs/REFERRAL_CONTESTS.md, "Ranking and ties"):
//  1. more confirmed paying friends;
//  2. tie → more paid (the contest currency's amounts) — only when every tied entry was paid entirely in
//     that currency; a tie group with mixed currencies skips to rule 3 (no FX conversion);
//  3. still tied → whoever reached the count first (the earlier last confirmation, to the second);
//  4. still tied → the entries share the place (standard competition ranking: 1, 1, 3).
func Rank(list []Standing) {
	// rule 2 applies per tie group (same count): comparable only if nobody in the group is mixed
	mixed := map[int]bool{}
	for _, s := range list {
		if s.Mixed {
			mixed[s.Qualified] = true
		}
	}
	key := func(s Standing) (int, int64, int64) {
		amount := s.AmountMinor
		if mixed[s.Qualified] {
			amount = 0
		}
		return s.Qualified, amount, s.LastAt.Truncate(time.Second).Unix()
	}
	sort.SliceStable(list, func(i, j int) bool {
		qi, ai, ti := key(list[i])
		qj, aj, tj := key(list[j])
		if qi != qj {
			return qi > qj
		}
		if ai != aj {
			return ai > aj
		}
		if ti != tj {
			return ti < tj
		}
		return list[i].OrgID.String() < list[j].OrgID.String() // stable display order only; the place is shared
	})
	for i := range list {
		if i > 0 {
			qa, aa, ta := key(list[i-1])
			qb, ab, tb := key(list[i])
			if qa == qb && aa == ab && ta == tb {
				list[i].Rank = list[i-1].Rank
				continue
			}
		}
		list[i].Rank = i + 1
	}
}

// inCountry returns the standings of one country (copies), ranked among themselves.
func inCountry(all []Standing, country string) []Standing {
	out := []Standing{}
	for _, s := range all {
		if s.Country == country {
			out = append(out, s)
		}
	}
	Rank(out)
	return out
}

// countriesOf lists the (non-empty) countries present, sorted.
func countriesOf(all []Standing) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range all {
		if s.Country != "" && !seen[s.Country] {
			seen[s.Country] = true
			out = append(out, s.Country)
		}
	}
	sort.Strings(out)
	return out
}

// FlagFriendsElsewhere: a country entry none of whose friends (with a known country) is in that country —
// flagged for review, not auto-approved (docs/REFERRAL_CONTESTS.md, "Which country").
const FlagFriendsElsewhere = "friends_elsewhere"

func countryFlags(s Standing) []string {
	if s.Country == "" {
		return []string{}
	}
	known := false
	for _, c := range s.payingCountries {
		if c == "" {
			continue
		}
		known = true
		if c == s.Country {
			return []string{}
		}
	}
	if known {
		return []string{FlagFriendsElsewhere}
	}
	return []string{}
}

// Gap is what an organization needs to move up: friends to pass the place above (to be sure of it, a tie
// may still lose on the tie-breaks), and friends to reach the minimum to win at all.
type Gap struct {
	ToNext    int `json:"toNext"`    // 0 when first
	NextRank  int `json:"nextRank"`  // the place above (0 when first)
	ToQualify int `json:"toQualify"` // 0 when the minimum is reached
}

// GapOf computes an organization's gap in a ranked list (mine = nil: not in the list yet, 0 friends).
func GapOf(list []Standing, org uuid.UUID, minQualified int) (*Standing, Gap) {
	var mine *Standing
	idx := -1
	for i := range list {
		if list[i].OrgID == org {
			mine, idx = &list[i], i
			break
		}
	}
	q := 0
	if mine != nil {
		q = mine.Qualified
	}
	g := Gap{ToQualify: max(minQualified-q, 0)}
	switch {
	case mine == nil && len(list) > 0:
		last := list[len(list)-1]
		g.NextRank, g.ToNext = last.Rank, last.Qualified+1
	case mine != nil && mine.Rank > 1:
		// the nearest entry with a better place
		for i := idx - 1; i >= 0; i-- {
			if list[i].Rank < mine.Rank {
				g.NextRank, g.ToNext = list[i].Rank, list[i].Qualified-q+1
				break
			}
		}
	}
	return mine, g
}

// Announce choices (organization.contest_announce): how a winner may be named publicly.
const (
	AnnouncePerson       = "person"
	AnnounceOrganization = "organization"
	AnnounceNickname     = "nickname"
	AnnounceAnonymous    = "anonymous"
)

// PublicName is the name a contest entry may be shown under publicly, or "" for anonymous ("an organization
// from <country>", rendered by the client). Without an answer (choice "") only an opt-in nickname shows.
// Never an email: a name that looks like one is withheld.
func PublicName(choice, person, orgName, nickname string) string {
	var name string
	switch choice {
	case AnnouncePerson:
		name = person
	case AnnounceOrganization:
		name = orgName
	case AnnounceNickname, "":
		name = nickname
	}
	name = strings.TrimSpace(name)
	if strings.Contains(name, "@") {
		return ""
	}
	return name
}
