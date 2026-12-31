package conformance_test

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// reservedWordSections maps each dialect of the suite to its section in
// SPEC.md's appendix "Reserved words".
var reservedWordSections = map[string]string{
	"postgresql": "PostgreSQL",
	"mysql":      "MySQL",
	"sqlite":     "SQLite",
	"duckdb":     "DuckDB",
	"bigquery":   "BigQuery",
	"spark":      "Spark",
	"opensearch": "OpenSearch",
}

// specReservedWords reads each dialect's list from the appendix "Reserved
// words" of the pinned SPEC.md: the words of the first text block of the
// dialect's section. It also checks the count that the section states
// ("101 words.").
func specReservedWords(t *testing.T) map[string][]string {
	t.Helper()
	raw, err := os.ReadFile("SPEC.md")
	if err != nil {
		t.Fatalf("read SPEC.md: %v", err)
	}
	spec := string(raw)
	start := strings.Index(spec, "\n## Reserved words\n")
	if start < 0 {
		t.Fatal(`SPEC.md has no "## Reserved words" section`)
	}
	appendix := spec[start+1:]
	if end := strings.Index(appendix[len("## "):], "\n## "); end >= 0 {
		appendix = appendix[:end+len("## ")]
	}
	countRE := regexp.MustCompile(`(\d+) words\.`)
	lists := map[string][]string{}
	for d, title := range reservedWordSections {
		i := strings.Index(appendix, "\n### "+title+"\n")
		if i < 0 {
			t.Fatalf("SPEC.md, Reserved words: no section %q", title)
		}
		section := appendix[i+1:]
		if j := strings.Index(section[len("### "):], "\n### "); j >= 0 {
			section = section[:j+len("### ")]
		}
		open := strings.Index(section, "```text\n")
		if open < 0 {
			t.Fatalf("SPEC.md, Reserved words, %s: no text block", title)
		}
		body := section[open+len("```text\n"):]
		closing := strings.Index(body, "```")
		if closing < 0 {
			t.Fatalf("SPEC.md, Reserved words, %s: unterminated text block", title)
		}
		words := strings.Fields(body[:closing])
		if m := countRE.FindStringSubmatch(section[:open]); m != nil {
			if n, _ := strconv.Atoi(m[1]); n != len(words) {
				t.Errorf("SPEC.md, Reserved words, %s: the section says %d words, its list has %d", title, n, len(words))
			}
		}
		lists[d] = words
	}
	return lists
}

// TestReservedWordsMatchSpec checks that each dialect refuses exactly the words
// of its list in SPEC.md's appendix "Reserved words": the set its
// ReservedKeywords returns is the list, and ValidateFieldName refuses each
// listed word in any case and accepts every word on another dialect's list
// that is not on its own (SPEC.md: "A port must not refuse a word because it
// is on another dialect's list").
func TestReservedWordsMatchSpec(t *testing.T) {
	lists := specReservedWords(t)
	all := map[string]bool{}
	for _, words := range lists {
		for _, w := range words {
			all[w] = true
		}
	}
	for _, d := range dialectNames {
		t.Run(d, func(t *testing.T) {
			want := slices.Clone(lists[d])
			slices.Sort(want)
			dia := newDialect(d)
			got := make([]string, 0, len(dia.ReservedKeywords()))
			for w := range dia.ReservedKeywords() {
				got = append(got, w)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				var extra, missing []string
				for _, w := range got {
					if !slices.Contains(want, w) {
						extra = append(extra, w)
					}
				}
				for _, w := range want {
					if !slices.Contains(got, w) {
						missing = append(missing, w)
					}
				}
				t.Errorf("ReservedKeywords differs from SPEC.md: refuses %d words not on the list %v, misses %d listed words %v",
					len(extra), extra, len(missing), missing)
			}
			on := map[string]bool{}
			for _, w := range want {
				on[w] = true
				for _, form := range []string{w, strings.ToUpper(w), strings.ToUpper(w[:1]) + w[1:]} {
					if dia.ValidateFieldName(form) == nil {
						t.Errorf("ValidateFieldName(%q) accepted a word on the list", form)
					}
				}
			}
			for w := range all {
				if !on[w] {
					if err := dia.ValidateFieldName(w); err != nil {
						t.Errorf("ValidateFieldName(%q) refused a word that is not on the list: %v", w, err)
					}
				}
			}
		})
	}
}
