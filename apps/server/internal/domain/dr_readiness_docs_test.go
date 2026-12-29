package domain

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// docs/dr-readiness.md holds the rule table a reader checks a verdict against,
// and until this test existed nothing held it to the Go table it describes.
// Two drifts had already happened by the time it was written: the page said
// there were 59 rules when there were 66, and copy.chain-broken had no row at
// all. A reader who looked up a finding's code and found nothing would have
// concluded the product invented it.
//
// So the page is checked rather than trusted. Every rule has exactly one row,
// every row names a rule, and each row quotes the rule's own summary, item,
// verdict and events as the code writes them. The docs' own sentence "do not
// reword one" is about the basis column, and the basis is compared in order.

// readinessDocPath finds docs/dr-readiness.md by walking up, as the contract
// test finds the contract: a module copied on its own resolves a fixed
// relative path differently than the repository does.
func readinessDocPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for range 8 {
		candidate := filepath.Join(dir, "docs", "dr-readiness.md")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("docs/dr-readiness.md not found; the rule table a reader checks a verdict against is unverified")
	return ""
}

// docBasisShort is the page's short name for each document. A basis with no
// document is this product's own rule and the page writes it P.
var docBasisShort = map[string]string{
	"":              "P",
	documentFinance: "F",
	documentGeneral: "G",
	documentNIST209: "N209",
	documentNIST53:  "N53",
}

// docRuleRow matches one row of a rule table. The code is in backticks in the
// first cell, which is what tells a rule row from the many other tables on the
// page.
var docRuleRow = regexp.MustCompile("^\\|\\s*`([a-z0-9.-]+)`\\s*\\|(.*)\\|\\s*$")

// docRuleCount matches the page's own count of the rules.
var docRuleCount = regexp.MustCompile(`There are \*\*(\d+) rules\*\*`)

type docRule struct {
	line    int
	events  string
	item    string
	verdict string
	summary string
	basis   string
}

func readinessDocRules(t *testing.T) (map[string]docRule, int) {
	t.Helper()
	raw, err := os.ReadFile(readinessDocPath(t))
	if err != nil {
		t.Fatalf("read docs/dr-readiness.md: %v", err)
	}
	rows := map[string]docRule{}
	stated := 0
	for number, line := range strings.Split(string(raw), "\n") {
		if match := docRuleCount.FindStringSubmatch(line); match != nil {
			stated, _ = strconv.Atoi(match[1])
		}
		match := docRuleRow.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		cells := strings.Split(match[2], "|")
		if len(cells) != 5 {
			continue // a table with a code in it that is not the rule table
		}
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		code := match[1]
		if previous, already := rows[code]; already {
			t.Errorf("%s has a row at line %d and another at line %d; nothing says which one a reader should believe",
				code, previous.line, number+1)
		}
		rows[code] = docRule{
			line: number + 1, events: cells[0], item: cells[1],
			verdict: cells[2], summary: cells[3], basis: cells[4],
		}
	}
	return rows, stated
}

// ruleDocEvents is the events cell the page should hold for a rule: "all" for
// a rule with no Events field, and otherwise the events in their own order.
func ruleDocEvents(rule ReadinessRule) string {
	if len(rule.Events) == 0 {
		return "all"
	}
	names := make([]string, 0, len(rule.Events))
	for _, event := range rule.Events {
		names = append(names, string(event))
	}
	return strings.Join(names, ", ")
}

// ruleDocBasis is the basis cell the page should hold, in the rule's own
// order, which is what the page says it is in.
func ruleDocBasis(t *testing.T, rule ReadinessRule) string {
	t.Helper()
	parts := make([]string, 0, len(rule.Basis))
	for _, basis := range rule.Basis {
		short, known := docBasisShort[basis.Document]
		if !known {
			t.Fatalf("%s cites %q, which docs/dr-readiness.md has no short name for; add it to the document table on the page and to docBasisShort",
				rule.Code, basis.Document)
		}
		if basis.Article == "" {
			parts = append(parts, short)
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s", short, basis.Article))
	}
	return strings.Join(parts, ", ")
}

func TestEveryReadinessRuleHasARowOnTheDocumentationPage(t *testing.T) {
	rows, _ := readinessDocRules(t)
	for _, rule := range ReadinessRules {
		row, documented := rows[rule.Code]
		if !documented {
			t.Errorf("%s fires in this engine and has no row in docs/dr-readiness.md, so a reader who looks its code up is told nothing",
				rule.Code)
			continue
		}
		if row.events != ruleDocEvents(rule) {
			t.Errorf("%s fires on %q and line %d of docs/dr-readiness.md says %q",
				rule.Code, ruleDocEvents(rule), row.line, row.events)
		}
		if row.item != string(rule.Item) {
			t.Errorf("%s judges %q and line %d of docs/dr-readiness.md says %q",
				rule.Code, rule.Item, row.line, row.item)
		}
		if row.verdict != string(rule.Verdict) {
			t.Errorf("%s reads %q and line %d of docs/dr-readiness.md says %q",
				rule.Code, rule.Verdict, row.line, row.verdict)
		}
		if row.summary != rule.Summary {
			t.Errorf("%s says\n  %q\nand line %d of docs/dr-readiness.md quotes\n  %q",
				rule.Code, rule.Summary, row.line, row.summary)
		}
		if want := ruleDocBasis(t, rule); row.basis != want {
			t.Errorf("%s rests on %q and line %d of docs/dr-readiness.md says %q",
				rule.Code, want, row.line, row.basis)
		}
	}
}

func TestNoRowOnTheDocumentationPageNamesARuleThisEngineDoesNotHave(t *testing.T) {
	rows, _ := readinessDocRules(t)
	for code, row := range rows {
		if _, ok := ReadinessRuleFor(code); !ok {
			t.Errorf("line %d of docs/dr-readiness.md describes %s, which no rule in this engine emits",
				row.line, code)
		}
	}
}

func TestTheDocumentationPageCountsTheRulesCorrectly(t *testing.T) {
	_, stated := readinessDocRules(t)
	if stated == 0 {
		t.Fatal("docs/dr-readiness.md no longer states how many rules there are; the sentence is what a reader checks their own count against")
	}
	if stated != len(ReadinessRules) {
		t.Errorf("docs/dr-readiness.md says there are %d rules and this engine holds %d", stated, len(ReadinessRules))
	}
}
