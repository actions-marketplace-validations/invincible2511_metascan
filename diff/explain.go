package diff

// Explanation describes a rule for the person who has to act on it.
type Explanation struct {
	// Meaning says what changed.
	Meaning string `json:"meaning"`
	// Affected says who notices. Empty for safe rules.
	Affected string `json:"affected,omitempty"`
	// Safely says how to make the change without breaking anyone. Empty for
	// safe rules.
	Safely string `json:"safely,omitempty"`
}

// Explain returns the explanation of the rule, which is empty for an unknown
// rule.
func (r Rule) Explain() Explanation { return explanations[r] }

var explanations = map[Rule]Explanation{
	RuleDatasetAdded: {
		Meaning: "A new table, view or topic. Nothing uses it yet.",
	},
	RuleDatasetRemoved: {
		Meaning:  "The table, view or topic no longer exists. A renamed one is reported this way too.",
		Affected: "Everyone who reads it or writes to it.",
		Safely:   "Move every client away first and remove it in a later release. For a rename in a database, a view can keep the old name working meanwhile.",
	},
	RuleDatasetKindChanged: {
		Meaning:  "The name now belongs to another kind of object, for example a view instead of a table.",
		Affected: "Writers, because a view may not accept writes, and tools that expect the old kind.",
		Safely:   "Create the new object under a new name, move clients to it, then remove the old one.",
	},
	RuleDescriptionChanged: {
		Meaning: "Only the comment changed.",
	},
	RulePropertyChanged: {
		Meaning: "A MySQL table setting such as the engine or the default collation changed. A new default collation applies to columns added later.",
	},

	RuleFieldAdded: {
		Meaning: "A new field that is nullable or has a default, so existing writers keep working.",
	},
	RuleFieldRemoved: {
		Meaning:  "The field no longer exists. A renamed field is reported this way too, next to an added field.",
		Affected: "Queries that name the field, and writers that still send it.",
		Safely:   "Release clients that no longer use the field, then remove it in a later release. For a rename, add the new field, write to both, copy the old values and move readers before you remove the old one.",
	},
	RuleFieldTypeChanged: {
		Meaning:  "The type changed in a way that is not known to keep every value the same.",
		Affected: "Readers that expect the old type, and writers whose values no longer fit.",
		Safely:   "Add a new field with the new type, write to both, copy the old values, move readers, then remove the old field.",
	},
	RuleFieldTypeWidened: {
		Meaning: "Every old value still fits and reads the same. Copies of the table in other systems may have their own length limit.",
	},
	RuleFieldMadeRequired: {
		Meaning:  "The field was nullable and is now NOT NULL.",
		Affected: "Writers that leave the field out or send NULL. The migration itself fails if the table still holds NULLs.",
		Safely:   "Make every writer set a value, fill in the existing NULLs, then add NOT NULL.",
	},
	RuleFieldMadeNullable: {
		Meaning: "The field was NOT NULL and now accepts NULL. Existing values stay, but readers can receive NULL once a writer sends it.",
	},
	RuleFieldDefaultChanged: {
		Meaning: "A default was added or changed, or dropped from a nullable field. Existing rows keep their values.",
	},
	RuleRequiredFieldAdded: {
		Meaning:  "A new NOT NULL field has no default.",
		Affected: "Writers that do not know the field: their inserts fail.",
		Safely:   "Add the field as nullable or with a default, make every writer set it, fill in the old rows, then add NOT NULL.",
	},
	RuleRequiredDefaultDropped: {
		Meaning:  "A NOT NULL field lost its default.",
		Affected: "Writers that leave the field out: their inserts fail.",
		Safely:   "Make every writer set a value, then drop the default.",
	},

	RulePrimaryKeyChanged: {
		Meaning:  "The primary key was added, removed or has different columns.",
		Affected: "Upserts, foreign keys and replication that rely on the key, and writers that send values the new key refuses.",
		Safely:   "Check the new columns for duplicates and NULLs, add a unique index on them, move clients that rely on the old key, then switch.",
	},
	RuleForeignKeyAdded: {
		Meaning:  "A foreign key now checks fields that clients already write.",
		Affected: "Writers that send values missing from the referenced table, and deletes in that table. The migration itself fails if existing rows do not match.",
		Safely:   "Fix the rows and writers that would break it first. In PostgreSQL, add it with NOT VALID and run VALIDATE CONSTRAINT afterwards to avoid a long lock.",
	},
	RuleForeignKeyOnNewField: {
		Meaning: "The foreign key covers only new nullable fields, which existing writers leave empty.",
	},
	RuleForeignKeyChanged: {
		Meaning:  "The foreign key uses other fields or points somewhere else.",
		Affected: "Writers that send values missing from the new target. The migration itself fails if existing rows do not match.",
		Safely:   "Make sure that every existing value and every writer matches the new target, then switch the key.",
	},
	RuleForeignKeyRemoved: {
		Meaning: "Writers can no longer fail on this key. The database also stops checking the link and stops any cascading delete.",
	},
	RuleForeignKeyRenamed: {
		Meaning: "The same foreign key has a new name.",
	},
	RuleIndexChanged: {
		Meaning: "An index that is not unique was added, removed or changed. Results stay the same, but queries can become faster or slower.",
	},
	RuleIndexRenamed: {
		Meaning: "The same index has a new name. Only clients that name the index notice, for example in a hint.",
	},
	RuleUniqueIndexAdded: {
		Meaning:  "A unique index was added, or its definition changed.",
		Affected: "Writers that send duplicates. The migration itself fails if duplicates exist.",
		Safely:   "Remove the duplicates and stop writers from creating new ones first. In PostgreSQL, build it with CREATE UNIQUE INDEX CONCURRENTLY so that writes are not blocked.",
	},
	RuleUniqueIndexRemoved: {
		Meaning:  "A unique index was removed or is no longer unique.",
		Affected: "Upserts that name its columns (ON CONFLICT) fail, and duplicates can appear.",
		Safely:   "Check that no upsert or foreign key uses it, and that clients can live with duplicates.",
	},

	RuleTopicPartitionsChanged: {
		Meaning:  "The partition count changed, so the same key can go to another partition. A lower count means that the topic was deleted and created again.",
		Affected: "Consumers that rely on the order per key, and stream processors that keep state per partition.",
		Safely:   "If the order per key matters, create a new topic with the new count and move producers and consumers to it.",
	},
	RuleTopicReplicationChanged: {
		Meaning: "Each message has more copies. Clients do not notice.",
	},
	RuleTopicReplicationReduced: {
		Meaning:  "Each message has fewer copies.",
		Affected: "Everyone, once brokers fail: messages are lost or unavailable sooner.",
		Safely:   "Keep three copies of data you cannot lose, and keep min.insync.replicas below the number of copies.",
	},
	RuleTopicRetentionChanged: {
		Meaning:  "Kafka may delete messages sooner. This is also reported when one side uses the broker default, which the snapshot does not hold.",
		Affected: "Consumers that are behind, or that read the topic again from the start.",
		Safely:   "Check the largest consumer lag and how far back anyone replays. Set the value on the topic itself so that the snapshot records it.",
	},
	RuleTopicCleanupPolicyChanged: {
		Meaning:  "Kafka now removes old messages in another way.",
		Affected: "With delete, consumers that expect the last value of every key. With compact, consumers that need every message, and producers that send messages without a key.",
		Safely:   "Create a new topic with the new policy and move clients to it, unless every client can handle the change.",
	},
	RuleTopicConfigChanged: {
		Meaning: "Another topic setting changed. Most do not affect clients. Check a lower max.message.bytes yourself, because larger messages are then refused.",
	},
}

// advice returns the rules behind changes that are breaking or risky and not
// allowed, in the order in which they are first reported.
func (r Report) advice() []Rule {
	var rules []Rule
	seen := map[Rule]bool{}
	for _, c := range r.Changes {
		if c.Allowed == "" && c.Severity != SeveritySafe && !seen[c.Rule] {
			seen[c.Rule] = true
			rules = append(rules, c.Rule)
		}
	}
	return rules
}
