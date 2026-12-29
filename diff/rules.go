package diff

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/invincible2511/metascan"
)

// Severity says how likely a change is to hurt existing users of a dataset.
type Severity string

const (
	// SeverityBreaking changes can make an existing reader or writer fail.
	SeverityBreaking Severity = "breaking"
	// SeverityRisky changes keep clients working but can lose data, ordering
	// or a guarantee that clients rely on.
	SeverityRisky Severity = "risky"
	SeveritySafe  Severity = "safe"
)

// Rule identifies why a change was reported. IDs are stable: they appear in
// JSON output and in allow files.
type Rule string

const (
	RuleDatasetAdded       Rule = "dataset-added"
	RuleDatasetRemoved     Rule = "dataset-removed"
	RuleDatasetKindChanged Rule = "dataset-kind-changed"
	RuleDescriptionChanged Rule = "description-changed"
	RulePropertyChanged    Rule = "property-changed"

	RuleFieldAdded             Rule = "field-added"
	RuleFieldRemoved           Rule = "field-removed"
	RuleFieldTypeChanged       Rule = "field-type-changed"
	RuleFieldTypeWidened       Rule = "field-type-widened"
	RuleFieldMadeRequired      Rule = "field-made-required"
	RuleFieldMadeNullable      Rule = "field-made-nullable"
	RuleFieldDefaultChanged    Rule = "field-default-changed"
	RuleRequiredFieldAdded     Rule = "required-field-added"
	RuleRequiredDefaultDropped Rule = "required-default-dropped"

	RulePrimaryKeyChanged    Rule = "primary-key-changed"
	RuleForeignKeyAdded      Rule = "foreign-key-added"
	RuleForeignKeyOnNewField Rule = "foreign-key-on-new-field"
	RuleForeignKeyChanged    Rule = "foreign-key-changed"
	RuleForeignKeyRemoved    Rule = "foreign-key-removed"
	RuleForeignKeyRenamed    Rule = "foreign-key-renamed"
	RuleIndexChanged         Rule = "index-changed"
	RuleIndexRenamed         Rule = "index-renamed"
	RuleUniqueIndexAdded     Rule = "unique-index-added"
	RuleUniqueIndexRemoved   Rule = "unique-index-removed"

	RuleTopicPartitionsChanged    Rule = "topic-partitions-changed"
	RuleTopicReplicationChanged   Rule = "topic-replication-changed"
	RuleTopicReplicationReduced   Rule = "topic-replication-reduced"
	RuleTopicRetentionChanged     Rule = "topic-retention-changed"
	RuleTopicCleanupPolicyChanged Rule = "topic-cleanup-policy-changed"
	RuleTopicConfigChanged        Rule = "topic-config-changed"
)

var severities = map[Rule]Severity{
	RuleDatasetAdded:       SeveritySafe,
	RuleDatasetRemoved:     SeverityBreaking,
	RuleDatasetKindChanged: SeverityBreaking,
	RuleDescriptionChanged: SeveritySafe,
	RulePropertyChanged:    SeveritySafe,

	RuleFieldAdded:             SeveritySafe,
	RuleFieldRemoved:           SeverityBreaking,
	RuleFieldTypeChanged:       SeverityBreaking,
	RuleFieldTypeWidened:       SeveritySafe,
	RuleFieldMadeRequired:      SeverityBreaking,
	RuleFieldMadeNullable:      SeveritySafe,
	RuleFieldDefaultChanged:    SeveritySafe,
	RuleRequiredFieldAdded:     SeverityBreaking,
	RuleRequiredDefaultDropped: SeverityBreaking,

	RulePrimaryKeyChanged:    SeverityBreaking,
	RuleForeignKeyAdded:      SeverityBreaking,
	RuleForeignKeyOnNewField: SeveritySafe,
	RuleForeignKeyChanged:    SeverityBreaking,
	RuleForeignKeyRemoved:    SeveritySafe,
	RuleForeignKeyRenamed:    SeveritySafe,
	RuleIndexChanged:         SeveritySafe,
	RuleIndexRenamed:         SeveritySafe,
	RuleUniqueIndexAdded:     SeverityBreaking,
	RuleUniqueIndexRemoved:   SeverityRisky,

	RuleTopicPartitionsChanged:    SeverityRisky,
	RuleTopicReplicationChanged:   SeveritySafe,
	RuleTopicReplicationReduced:   SeverityRisky,
	RuleTopicRetentionChanged:     SeverityRisky,
	RuleTopicCleanupPolicyChanged: SeverityRisky,
	RuleTopicConfigChanged:        SeveritySafe,
}

// Rules returns every rule ID in alphabetical order.
func Rules() []Rule { return slices.Sorted(maps.Keys(severities)) }

// Severity returns the severity of the rule, or "" for an unknown rule.
func (r Rule) Severity() Severity { return severities[r] }

var (
	varLength = regexp.MustCompile(`^(character varying|varchar|varbinary|bit varying)(?:\((\d+)\))?((?:\[\])*)$`)
	decimal   = regexp.MustCompile(`^(numeric|decimal)\((\d+),(\d+)\)(.*)$`)
)

// widens reports whether every value of type from is stored unchanged by type
// to and still looks the same to a reader. Integer types are left out on
// purpose: a client that reads integer into 32 bits can overflow on bigint.
func widens(from, to string) bool {
	if f := varLength.FindStringSubmatch(from); f != nil {
		if f[1] == "character varying" && to == "text"+f[3] {
			return true
		}
		t := varLength.FindStringSubmatch(to)
		return t != nil && f[1] == t[1] && f[3] == t[3] && (t[2] == "" || f[2] != "" && atLeast(t[2], f[2]))
	}
	if f := decimal.FindStringSubmatch(from); f != nil {
		t := decimal.FindStringSubmatch(to)
		return t != nil && f[1] == t[1] && f[3] == t[3] && f[4] == t[4] && atLeast(t[2], f[2])
	}
	return false
}

func atLeast(a, b string) bool {
	x, errX := strconv.ParseInt(a, 10, 64)
	y, errY := strconv.ParseInt(b, 10, 64)
	return errX == nil && errY == nil && x >= y
}

// configRule classifies a topic config change. An empty value means the topic
// has no override and uses the broker default, which the snapshot lacks.
func configRule(name, before, after string) Rule {
	switch name {
	case "retention.ms", "retention.bytes":
		if !keepsAtLeast(before, after) {
			return RuleTopicRetentionChanged
		}
	case "cleanup.policy":
		if cleanupPolicy(before) != cleanupPolicy(after) {
			return RuleTopicCleanupPolicyChanged
		}
	}
	return RuleTopicConfigChanged
}

// keepsAtLeast reports whether the new retention is known to keep everything
// the old one kept. -1 is unlimited.
func keepsAtLeast(before, after string) bool {
	return after == "-1" || before != "-1" && atLeast(after, before)
}

// cleanupPolicy normalises a policy list; Kafka's own default is delete.
func cleanupPolicy(v string) string {
	if strings.TrimSpace(v) == "" {
		return "delete"
	}
	parts := strings.Split(v, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	slices.Sort(parts)
	return strings.Join(slices.Compact(parts), ",")
}

// onlyNewOptionalFields reports whether every column was added in this diff,
// is nullable and has no default. Existing writers leave such columns NULL,
// which satisfies a foreign key.
func onlyNewOptionalFields(columns []string, o, n metascan.Dataset) bool {
	for _, col := range columns {
		if _, existed := o.Field(col); existed {
			return false
		}
		f, ok := n.Field(col)
		if !ok || !f.Nullable || f.Default != nil {
			return false
		}
	}
	return len(columns) > 0
}
