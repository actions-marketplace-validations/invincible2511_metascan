package diff_test

import (
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/invincible2511/metascan"
	"github.com/invincible2511/metascan/diff"
)

func field(name, typ string) metascan.Field {
	return metascan.Field{Name: name, Type: typ, Nullable: true}
}

func fk(name, column string) metascan.ForeignKey {
	return metascan.ForeignKey{Name: name, Columns: []string{column}, ReferencedDataset: "public.c", ReferencedColumns: []string{"id"}}
}

func topic(partitions, replication int, configs ...string) metascan.Dataset {
	m := map[string]string{}
	for i := 0; i < len(configs); i += 2 {
		m[configs[i]] = configs[i+1]
	}
	return metascan.Dataset{Name: "t", Kind: metascan.KindTopic, Topic: &metascan.Topic{Partitions: partitions, ReplicationFactor: replication, Configs: m}}
}

func TestRules(t *testing.T) {
	const breaking, risky, safe = diff.SeverityBreaking, diff.SeverityRisky, diff.SeveritySafe
	typed := func(typ string) metascan.Dataset { return table("t", field("x", typ)) }
	keyed := func(d metascan.Dataset, keys ...metascan.ForeignKey) metascan.Dataset {
		d.ForeignKeys = keys
		return d
	}
	indexed := func(ix ...metascan.Index) metascan.Dataset {
		d := typed("text")
		d.Indexes = ix
		return d
	}
	required := metascan.Field{Name: "x", Type: "text"}
	defaulted := metascan.Field{Name: "x", Type: "text", Default: ptr("'a'")}
	plain := metascan.Index{Name: "a", Columns: []string{"x"}}
	unique := metascan.Index{Name: "a", Columns: []string{"x"}, Unique: true}
	named := func(ix metascan.Index, name string) metascan.Index { ix.Name = name; return ix }

	type change struct {
		rule     diff.Rule
		severity diff.Severity
	}
	tests := []struct {
		name          string
		before, after []metascan.Dataset
		want          []change
	}{
		{"dataset added", nil, []metascan.Dataset{typed("text")}, []change{{diff.RuleDatasetAdded, safe}}},
		{"dataset removed", []metascan.Dataset{typed("text")}, nil, []change{{diff.RuleDatasetRemoved, breaking}}},
		{"dataset kind", one(typed("text")), one(with(typed("text"), func(d *metascan.Dataset) { d.Kind = metascan.KindView })), []change{{diff.RuleDatasetKindChanged, breaking}}},
		{"description", one(typed("text")), one(with(typed("text"), func(d *metascan.Dataset) { d.Description = "d" })), []change{{diff.RuleDescriptionChanged, safe}}},
		{"property", one(typed("text")), one(with(typed("text"), func(d *metascan.Dataset) { d.Properties = map[string]string{"engine": "x"} })), []change{{diff.RulePropertyChanged, safe}}},

		{"optional field added", one(table("t")), one(typed("text")), []change{{diff.RuleFieldAdded, safe}}},
		{"required field added", one(table("t")), one(table("t", required)), []change{{diff.RuleRequiredFieldAdded, breaking}}},
		{"field removed", one(typed("text")), one(table("t")), []change{{diff.RuleFieldRemoved, breaking}}},
		{"field made required", one(typed("text")), one(table("t", required)), []change{{diff.RuleFieldMadeRequired, breaking}}},
		{"field made nullable", one(table("t", required)), one(typed("text")), []change{{diff.RuleFieldMadeNullable, safe}}},
		{"default added", one(table("t", required)), one(table("t", defaulted)), []change{{diff.RuleFieldDefaultChanged, safe}}},
		{"required default dropped", one(table("t", defaulted)), one(table("t", required)), []change{{diff.RuleRequiredDefaultDropped, breaking}}},
		{"type widened", one(typed("character varying(20)")), one(typed("character varying(50)")), []change{{diff.RuleFieldTypeWidened, safe}}},
		{"type narrowed", one(typed("character varying(50)")), one(typed("character varying(20)")), []change{{diff.RuleFieldTypeChanged, breaking}}},

		{"primary key", one(typed("text")), one(with(typed("text"), func(d *metascan.Dataset) { d.PrimaryKey = []string{"x"} })), []change{{diff.RulePrimaryKeyChanged, breaking}}},
		{"foreign key on existing field", one(typed("text")), one(keyed(typed("text"), fk("a", "x"))), []change{{diff.RuleForeignKeyAdded, breaking}}},
		{"foreign key on new optional field", one(table("t")), one(keyed(typed("text"), fk("a", "x"))), []change{{diff.RuleFieldAdded, safe}, {diff.RuleForeignKeyOnNewField, safe}}},
		{"foreign key on new field with default", one(table("t")), one(keyed(table("t", with0(field("x", "text"), "'a'")), fk("a", "x"))), []change{{diff.RuleFieldAdded, safe}, {diff.RuleForeignKeyAdded, breaking}}},
		{"foreign key removed", one(keyed(typed("text"), fk("a", "x"))), one(typed("text")), []change{{diff.RuleForeignKeyRemoved, safe}}},
		{"foreign key renamed", one(keyed(typed("text"), fk("a", "x"))), one(keyed(typed("text"), fk("b", "x"))), []change{{diff.RuleForeignKeyRenamed, safe}}},
		{"foreign key changed", one(keyed(table("t", field("x", "text"), field("y", "text")), fk("a", "x"))), one(keyed(table("t", field("x", "text"), field("y", "text")), fk("a", "y"))), []change{{diff.RuleForeignKeyChanged, breaking}}},
		{"second equal foreign key is an addition", one(keyed(typed("text"), fk("a", "x"))), one(keyed(typed("text"), fk("b", "x"), fk("c", "x"))), []change{{diff.RuleForeignKeyRenamed, safe}, {diff.RuleForeignKeyAdded, breaking}}},

		{"index added", one(indexed()), one(indexed(plain)), []change{{diff.RuleIndexChanged, safe}}},
		{"index renamed", one(indexed(plain)), one(indexed(named(plain, "b"))), []change{{diff.RuleIndexRenamed, safe}}},
		{"unique index renamed", one(indexed(unique)), one(indexed(named(unique, "b"))), []change{{diff.RuleIndexRenamed, safe}}},
		{"unique index renamed and changed", one(indexed(unique)), one(indexed(metascan.Index{Name: "b", Columns: []string{"y"}, Unique: true})), []change{{diff.RuleUniqueIndexRemoved, risky}, {diff.RuleUniqueIndexAdded, breaking}}},
		{"unique index added", one(indexed()), one(indexed(unique)), []change{{diff.RuleUniqueIndexAdded, breaking}}},
		{"unique index removed", one(indexed(unique)), one(indexed()), []change{{diff.RuleUniqueIndexRemoved, risky}}},
		{"index made unique", one(indexed(plain)), one(indexed(unique)), []change{{diff.RuleUniqueIndexAdded, breaking}}},
		{"index no longer unique", one(indexed(unique)), one(indexed(plain)), []change{{diff.RuleUniqueIndexRemoved, risky}}},

		{"partitions", one(topic(3, 3)), one(topic(6, 3)), []change{{diff.RuleTopicPartitionsChanged, risky}}},
		{"replication raised", one(topic(3, 2)), one(topic(3, 3)), []change{{diff.RuleTopicReplicationChanged, safe}}},
		{"replication reduced", one(topic(3, 3)), one(topic(3, 2)), []change{{diff.RuleTopicReplicationReduced, risky}}},
		{"retention shortened", one(topic(1, 1, "retention.ms", "1000")), one(topic(1, 1, "retention.ms", "999")), []change{{diff.RuleTopicRetentionChanged, risky}}},
		{"retention lengthened", one(topic(1, 1, "retention.ms", "999")), one(topic(1, 1, "retention.ms", "1000")), []change{{diff.RuleTopicConfigChanged, safe}}},
		{"retention made unlimited", one(topic(1, 1, "retention.bytes", "1000")), one(topic(1, 1, "retention.bytes", "-1")), []change{{diff.RuleTopicConfigChanged, safe}}},
		{"retention no longer unlimited", one(topic(1, 1, "retention.ms", "-1")), one(topic(1, 1, "retention.ms", "1000")), []change{{diff.RuleTopicRetentionChanged, risky}}},
		{"retention back to an unknown default", one(topic(1, 1, "retention.ms", "1000")), one(topic(1, 1)), []change{{diff.RuleTopicRetentionChanged, risky}}},
		{"compaction turned off", one(topic(1, 1, "cleanup.policy", "compact")), one(topic(1, 1, "cleanup.policy", "delete")), []change{{diff.RuleTopicCleanupPolicyChanged, risky}}},
		{"cleanup policy reordered", one(topic(1, 1, "cleanup.policy", "compact,delete")), one(topic(1, 1, "cleanup.policy", "delete, compact")), []change{{diff.RuleTopicConfigChanged, safe}}},
		{"default cleanup policy made explicit", one(topic(1, 1)), one(topic(1, 1, "cleanup.policy", "delete")), []change{{diff.RuleTopicConfigChanged, safe}}},
	}

	seen := map[diff.Rule]bool{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []change
			for _, c := range diff.Compare(catalog(tt.before...), catalog(tt.after...)).Changes {
				got = append(got, change{c.Rule, c.Severity})
				if c.Breaking != (c.Severity == breaking) {
					t.Errorf("Breaking = %v for severity %s", c.Breaking, c.Severity)
				}
			}
			for _, c := range got {
				seen[c.rule] = true
			}
			slices.SortFunc(got, func(a, b change) int { return slices.Index(tt.want, a) - slices.Index(tt.want, b) })
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
	for _, r := range diff.Rules() {
		if !seen[r] {
			t.Errorf("rule %s has no test", r)
		}
	}
}

func one(d metascan.Dataset) []metascan.Dataset { return []metascan.Dataset{d} }

func with0(f metascan.Field, def string) metascan.Field {
	f.Default = ptr(def)
	return f
}

func TestTypeWidening(t *testing.T) {
	tests := []struct {
		from, to string
		widened  bool
	}{
		{"character varying(20)", "character varying", true},
		{"character varying(20)", "text", true},
		{"character varying", "text", true},
		{"character varying(20)[]", "character varying(50)[]", true},
		{"character varying(20)[]", "text[]", true},
		{"varchar(20)", "varchar(255)", true},
		{"varbinary(20)", "varbinary(50)", true},
		{"numeric(10,2)", "numeric(12,2)", true},
		{"decimal(10,2) unsigned", "decimal(12,2) unsigned", true},

		{"character varying", "character varying(50)", false},
		{"character varying(20)", "text[]", false},
		{"character varying(20)", "character varying(50)[]", false},
		{"varchar(20)", "text", false},
		{"varchar(20)", "varbinary(50)", false},
		{"character(20)", "character(50)", false},
		{"text", "character varying(50)", false},
		{"numeric(10,2)", "numeric(12,4)", false},
		{"numeric(12,2)", "numeric(10,2)", false},
		{"decimal(10,2) unsigned", "decimal(12,2)", false},
		{"integer", "bigint", false},
	}
	for _, tt := range tests {
		r := diff.Compare(catalog(table("t", field("x", tt.from))), catalog(table("t", field("x", tt.to))))
		if got := r.Changes[0].Rule == diff.RuleFieldTypeWidened; got != tt.widened {
			t.Errorf("%s -> %s: widened = %v, want %v", tt.from, tt.to, got, tt.widened)
		}
	}
}

func TestReadmeListsEveryRule(t *testing.T) {
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]string{}
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\|.*\\| (breaking|risky|safe) \\|\r?$").FindAllStringSubmatch(string(readme), -1) {
		documented[m[1]] = m[2]
	}
	for _, r := range diff.Rules() {
		if documented[string(r)] != string(r.Severity()) {
			t.Errorf("README lists %s as %q, want %q", r, documented[string(r)], r.Severity())
		}
		delete(documented, string(r))
	}
	if len(documented) > 0 {
		t.Errorf("README lists unknown rules: %v", documented)
	}
}
