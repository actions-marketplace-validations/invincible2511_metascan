package diff_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/invincible2511/metascan/diff"
)

func TestEveryRuleIsExplained(t *testing.T) {
	for _, r := range diff.Rules() {
		e := r.Explain()
		if e.Meaning == "" {
			t.Errorf("%s: no meaning", r)
		}
		safe := r.Severity() == diff.SeveritySafe
		if safe != (e.Affected == "") || safe != (e.Safely == "") {
			t.Errorf("%s is %s: Affected and Safely must be set for breaking and risky rules only", r, r.Severity())
		}
	}
	if e := diff.Rule("nope").Explain(); e != (diff.Explanation{}) {
		t.Errorf("unknown rule explained as %+v", e)
	}
}

func TestAdviceOncePerRuleAndNotForAllowed(t *testing.T) {
	r := diff.Report{Changes: []diff.Change{
		{Dataset: "a", Name: "x", Rule: diff.RuleFieldRemoved, Severity: diff.SeverityBreaking},
		{Dataset: "a", Name: "y", Rule: diff.RuleFieldRemoved, Severity: diff.SeverityBreaking},
		{Dataset: "a", Rule: diff.RuleDatasetRemoved, Severity: diff.SeverityBreaking, Allowed: "unused"},
		{Dataset: "a", Name: "z", Rule: diff.RuleFieldAdded, Severity: diff.SeveritySafe},
	}}
	var text, md strings.Builder
	if err := r.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"text": text.String(), "markdown": md.String()} {
		if n := strings.Count(out, diff.RuleFieldRemoved.Explain().Safely); n != 1 {
			t.Errorf("%s: advice for field-removed appears %d times, want 1", name, n)
		}
		if strings.Contains(out, diff.RuleDatasetRemoved.Explain().Safely) {
			t.Errorf("%s: advice for an allowed change", name)
		}
	}
}

func TestNewAllowListNeedsAReason(t *testing.T) {
	l := diff.NewAllowList([]diff.Change{{Rule: diff.RuleFieldRemoved, Dataset: "a", Name: "x"}})
	if len(l.Allow) != 1 || l.Allow[0] != (diff.Allow{Rule: diff.RuleFieldRemoved, Dataset: "a", Name: "x"}) {
		t.Fatalf("NewAllowList() = %+v", l)
	}
	path := filepath.Join(t.TempDir(), "allow.json")
	if err := os.WriteFile(path, []byte(`{"version":"1","allow":[{"rule":"field-removed","dataset":"a","name":"x","reason":""}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := diff.ReadAllowFile(path); err == nil || !strings.Contains(err.Error(), "reason is required") {
		t.Errorf("a template without a reason was accepted: %v", err)
	}
}
