package landingpage

import (
	"fmt"
	"strings"
)

// Menu categories. A menu page's config may hold
//
//	"categoryGroups": [{"id": "course", "name": "Course", "categories": [{"id": "soups", "name": "Soups"}, …]}, …]
//
// and each of its items "categories": ["soups", "vegan"] — ids, so renaming a category renames it on
// every dish. Names translate like any other text ("name@he", see Localize). The published page shows
// the used categories as filter chips: OR within a group, AND across groups.

// FilterGroup is one row of a menu's category filter: a group and those of its categories that dishes use.
type FilterGroup struct {
	ID, Name string
	Cats     []FilterCat
}

// FilterCat is one filter chip.
type FilterCat struct {
	ID, Name, Group string
}

// menuFilters returns the category groups for a menu's filter, keeping only the categories some shown
// dish has (and the groups left with any). A dish is shown when it has a title, text or picture; in the
// editor's preview (editing) every dish is. nil when no dish has a category, so the page has no filter.
func menuFilters(data map[string]any, editing bool) []FilterGroup {
	used := map[string]bool{}
	for _, it := range asList(data["items"]) {
		m, ok := it.(map[string]any)
		if !ok || (!editing && !truthy(m["title"]) && !truthy(m["text"]) && !truthy(m["image"])) {
			continue
		}
		for _, id := range idList(m["categories"]) {
			used[id] = true
		}
	}
	if len(used) == 0 {
		return nil
	}
	var out []FilterGroup
	for _, g := range asList(data["categoryGroups"]) {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		fg := FilterGroup{ID: str(gm["id"]), Name: str(gm["name"])}
		for _, c := range asList(gm["categories"]) {
			cm, ok := c.(map[string]any)
			if !ok {
				continue
			}
			id := str(cm["id"])
			if id != "" && used[id] {
				fg.Cats = append(fg.Cats, FilterCat{ID: id, Name: str(cm["name"]), Group: fg.ID})
			}
		}
		if len(fg.Cats) > 0 {
			out = append(out, fg)
		}
	}
	return out
}

// catIDs joins an item's category ids with spaces (ids never contain whitespace).
func catIDs(v any) string {
	return strings.Join(idList(v), " ")
}

func idList(v any) []string {
	var out []string
	for _, x := range asList(v) {
		if s := strings.TrimSpace(str(x)); s != "" && !strings.ContainsAny(s, " \t\n") {
			out = append(out, s)
		}
	}
	return out
}

// LinkSlot is one used button of a link-in-bio page: Index is its slot (0 for link1 … 4 for link5).
type LinkSlot struct {
	Index      int
	Label, URL string
}

// linkSlots lists the link-in-bio slots link1..link5 that have a text or a URL, in order.
func linkSlots(data map[string]any) []LinkSlot {
	var out []LinkSlot
	for n := 1; n <= 5; n++ {
		label, url := str(data[fmt.Sprintf("link%dLabel", n)]), str(data[fmt.Sprintf("link%dUrl", n)])
		if strings.TrimSpace(label) != "" || strings.TrimSpace(url) != "" {
			out = append(out, LinkSlot{Index: n - 1, Label: label, URL: url})
		}
	}
	return out
}

func asList(v any) []any {
	switch l := v.(type) {
	case []any:
		return l
	case []string:
		out := make([]any, len(l))
		for i, s := range l {
			out[i] = s
		}
		return out
	case []map[string]any:
		out := make([]any, len(l))
		for i, m := range l {
			out[i] = m
		}
		return out
	}
	return nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// truthy mirrors the template's notion of a set value for a string field.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	}
	return true
}
