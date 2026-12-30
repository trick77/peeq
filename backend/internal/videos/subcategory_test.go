package videos

import (
	"strings"
	"testing"
)

func TestSubcategoriesCoverEveryClassifiableCategory(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Subcategories {
		if seen[s.Key()] {
			t.Fatalf("duplicate subcategory %q", s.Key())
		}
		seen[s.Key()] = true
		if !ValidCategory(s.Category) || s.Category == UncategorizedCategory {
			t.Fatalf("subcategory %q hangs off %q, which is not a classifiable category", s.Key(), s.Category)
		}
		if s.Label == "" {
			t.Fatalf("subcategory %q has no label", s.Key())
		}
		if strings.ContainsAny(s.Hint, "\n\r") || strings.ContainsAny(s.ID, "/ ") {
			t.Fatalf("subcategory %q: newline in hint or separator in id", s.Key())
		}
	}
	// The forced-choice lesson from the category enum: without an escape the
	// model files a misfit under a confidently wrong neighbour.
	for _, c := range ClassifiableCategories() {
		subs := SubcategoriesFor(c.ID)
		if len(subs) < 3 {
			t.Fatalf("category %q has %d subcategories, want a real split", c.ID, len(subs))
		}
		if subs[len(subs)-1].ID != OtherSubcategory {
			t.Fatalf("category %q must end in %q", c.ID, OtherSubcategory)
		}
	}
	if len(SubcategoriesFor(UncategorizedCategory)) != 0 {
		t.Fatal("the fallback category carries no subcategories")
	}
}
