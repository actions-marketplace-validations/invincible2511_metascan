package diff_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/invincible2511/metascan"
	"github.com/invincible2511/metascan/diff"
)

func TestReadAllowFile(t *testing.T) {
	tests := []struct {
		name, content, wantErr string
	}{
		{"valid", `{"version":"1","allow":[{"rule":"field-removed","dataset":"a","name":"b","reason":"r","expires":"2027-01-31"}]}`, ""},
		{"empty list", `{"version":"1","allow":[]}`, ""},
		{"no version", `{"allow":[]}`, "unsupported version"},
		{"misspelt key", `{"version":"1","allow":[{"rule":"field-removed","dataset":"a","reason":"r","expire":"2027-01-31"}]}`, "expire"},
		{"unknown rule", `{"version":"1","allow":[{"rule":"x","dataset":"a","reason":"r"}]}`, `unknown rule "x"`},
		{"no dataset", `{"version":"1","allow":[{"rule":"field-removed","reason":"r"}]}`, "dataset is required"},
		{"no reason", `{"version":"1","allow":[{"rule":"field-removed","dataset":"a"}]}`, "reason is required"},
		{"bad date", `{"version":"1","allow":[{"rule":"field-removed","dataset":"a","reason":"r","expires":"31/01/2027"}]}`, "expires must be a date"},
		{"trailing data", `{"version":"1","allow":[]} {}`, "unexpected data"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "allow.json")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := diff.ReadAllowFile(path)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestApply(t *testing.T) {
	compare := func() diff.Report {
		return diff.Compare(catalog(table("users", id, email), table("old", id)), catalog(table("users", id)))
	}
	day := time.Date(2027, 1, 31, 23, 0, 0, 0, time.UTC)
	entry := diff.Allow{Rule: diff.RuleFieldRemoved, Dataset: "public.users", Name: "email", Reason: "unused", Expires: "2027-01-31"}
	edit := func(f func(*diff.Allow)) diff.Allow { e := entry; f(&e); return e }

	tests := []struct {
		name         string
		entry        diff.Allow
		now          time.Time
		wantBreaking int
		wantWarning  string
	}{
		{"applies on the last day", entry, day, 1, ""},
		{"expires the day after", entry, day.Add(2 * time.Hour), 2, "expired on 2027-01-31"},
		{"other field", edit(func(a *diff.Allow) { a.Name = "id" }), day, 2, "matches no change"},
		{"missing name does not allow every field", edit(func(a *diff.Allow) { a.Name = "" }), day, 2, "matches no change"},
		{"other dataset", edit(func(a *diff.Allow) { a.Dataset = "public.old" }), day, 2, "matches no change"},
		{"other rule", edit(func(a *diff.Allow) { a.Rule = diff.RuleFieldAdded }), day, 2, "matches no change"},
		{"dataset", diff.Allow{Rule: diff.RuleDatasetRemoved, Dataset: "public.old", Reason: "moved"}, day, 1, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := compare()
			warnings := strings.Join(r.Apply(diff.AllowList{Version: "1", Allow: []diff.Allow{tt.entry}}, tt.now), "\n")
			if r.BreakingCount() != tt.wantBreaking {
				t.Errorf("BreakingCount() = %d, want %d", r.BreakingCount(), tt.wantBreaking)
			}
			if !strings.Contains(warnings, tt.wantWarning) || tt.wantWarning == "" && warnings != "" {
				t.Errorf("warnings = %q, want %q", warnings, tt.wantWarning)
			}
		})
	}
}

func TestWriteMarkdown(t *testing.T) {
	evil := metascan.Field{Name: "a|b`</code><img src=x>\n@team", Type: "text", Nullable: true}
	r := diff.Compare(catalog(table("users", id, email), topic(3, 3)), catalog(table("users", id, evil), topic(6, 3)))
	r.Apply(diff.AllowList{Allow: []diff.Allow{{Rule: diff.RuleFieldRemoved, Dataset: "public.users", Name: "email", Reason: "unused"}}}, time.Now())
	var buf bytes.Buffer
	if err := r.WriteMarkdown(&buf); err != nil {
		t.Fatal(err)
	}
	want := `**metascan:** 3 changes, 0 breaking, 1 risky, 1 allowed

| Level | Dataset | Change | Rule |
|---|---|---|---|
| **risky** | <code>t</code> | <code>&#126; topic: partitions 3 -&gt; 6</code> | <code>topic-partitions-changed</code> |

How to make these changes safely:

- <code>topic-partitions-changed</code>: ` + diff.RuleTopicPartitionsChanged.Explain().Safely + `

| Allowed | Change | Rule | Reason |
|---|---|---|---|
| <code>public.users</code> | <code>- field email: text</code> | <code>field-removed</code> | <code>unused</code> |

<details><summary>1 safe change</summary>

| Dataset | Change | Rule |
|---|---|---|
| <code>public.users</code> | <code>+ field a&#124;b&#96;&lt;/code&gt;&lt;img src=x&gt; &#64;team: text</code> | <code>field-added</code> |

</details>
`
	if buf.String() != want {
		t.Errorf("WriteMarkdown() =\n%s\nwant:\n%s", buf.String(), want)
	}
}
