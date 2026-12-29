// Package diff compares two catalog snapshots and classifies each difference
// as breaking, risky or safe, for schema-drift checks.
//
// Every change carries the Rule that matched, and the rule decides the
// Severity. Field positions are ignored.
package diff

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/invincible2511/metascan"
)

// Action is what happened to an object between two snapshots.
type Action string

const (
	Added    Action = "added"
	Removed  Action = "removed"
	Modified Action = "modified"
)

// Object is the kind of thing that changed.
type Object string

const (
	ObjectDataset    Object = "dataset"
	ObjectField      Object = "field"
	ObjectPrimaryKey Object = "primary_key"
	ObjectForeignKey Object = "foreign_key"
	ObjectIndex      Object = "index"
	ObjectTopic      Object = "topic"
	ObjectConfig     Object = "config"
	ObjectProperty   Object = "property"
)

// Change is a single difference between two snapshots.
type Change struct {
	Action  Action `json:"action"`
	Object  Object `json:"object"`
	Dataset string `json:"dataset"`
	// Name identifies the field, index, foreign key, config or property.
	Name string `json:"name,omitempty"`
	// Attribute is the attribute that was modified, for example "type".
	Attribute string `json:"attribute,omitempty"`
	Old       string `json:"old,omitempty"`
	New       string `json:"new,omitempty"`
	Breaking  bool   `json:"breaking"`

	Rule     Rule     `json:"rule"`
	Severity Severity `json:"severity"`
	// Allowed is the reason given in an allow file. Allowed changes stay in
	// the report but no longer count as breaking or risky.
	Allowed string `json:"allowed,omitempty"`
}

// Report is the result of Compare.
type Report struct {
	Changes []Change `json:"changes"`
}

// HasBreaking reports whether any change is breaking and not allowed.
func (r Report) HasBreaking() bool { return r.BreakingCount() > 0 }

// BreakingCount returns the number of breaking changes that are not allowed.
func (r Report) BreakingCount() int { return r.count(SeverityBreaking) }

// RiskyCount returns the number of risky changes that are not allowed.
func (r Report) RiskyCount() int { return r.count(SeverityRisky) }

// AllowedCount returns the number of changes covered by an allow file.
func (r Report) AllowedCount() int {
	n := 0
	for _, c := range r.Changes {
		if c.Allowed != "" {
			n++
		}
	}
	return n
}

func (r Report) count(s Severity) int {
	n := 0
	for _, c := range r.Changes {
		if c.Severity == s && c.Allowed == "" {
			n++
		}
	}
	return n
}

type key struct{ ns, name string }

// Compare returns the changes needed to turn before into after.
func Compare(before, after metascan.Catalog) Report {
	olds := index(before.Datasets)
	news := index(after.Datasets)

	r := Report{Changes: []Change{}}
	for _, k := range sortedKeys(olds, news) {
		o, inOld := olds[k]
		n, inNew := news[k]
		switch {
		case !inNew:
			r.add(RuleDatasetRemoved, Change{Action: Removed, Object: ObjectDataset, Dataset: o.ID(), Old: o.Kind})
		case !inOld:
			r.add(RuleDatasetAdded, Change{Action: Added, Object: ObjectDataset, Dataset: n.ID(), New: n.Kind})
		default:
			r.compareDataset(o, n)
		}
	}
	return r
}

func (r *Report) add(rule Rule, c Change) {
	c.Rule, c.Severity = rule, rule.Severity()
	c.Breaking = c.Severity == SeverityBreaking
	r.Changes = append(r.Changes, c)
}

func (r *Report) compareDataset(o, n metascan.Dataset) {
	id := n.ID()
	if o.Kind != n.Kind {
		r.add(RuleDatasetKindChanged, Change{Action: Modified, Object: ObjectDataset, Dataset: id, Attribute: "kind", Old: o.Kind, New: n.Kind})
	}
	if o.Description != n.Description {
		r.add(RuleDescriptionChanged, Change{Action: Modified, Object: ObjectDataset, Dataset: id, Attribute: "description", Old: o.Description, New: n.Description})
	}
	r.compareFields(id, o, n)
	if !slices.Equal(o.PrimaryKey, n.PrimaryKey) {
		c := Change{Object: ObjectPrimaryKey, Dataset: id, Old: list(o.PrimaryKey), New: list(n.PrimaryKey)}
		switch {
		case len(o.PrimaryKey) == 0:
			c.Action = Added
		case len(n.PrimaryKey) == 0:
			c.Action = Removed
		default:
			c.Action = Modified
		}
		r.add(RulePrimaryKeyChanged, c)
	}
	r.compareForeignKeys(id, o, n)
	r.compareIndexes(id, o.Indexes, n.Indexes)
	r.compareTopic(id, o.Topic, n.Topic)
	r.compareMap(id, ObjectProperty, o.Properties, n.Properties, func(_, _, _ string) Rule { return RulePropertyChanged })
}

func (r *Report) compareFields(id string, o, n metascan.Dataset) {
	for _, of := range o.Fields {
		if _, ok := n.Field(of.Name); !ok {
			r.add(RuleFieldRemoved, Change{Action: Removed, Object: ObjectField, Dataset: id, Name: of.Name, Old: of.Type})
		}
	}
	for _, nf := range n.Fields {
		of, ok := o.Field(nf.Name)
		if !ok {
			rule := RuleFieldAdded
			if !nf.Nullable && nf.Default == nil && n.Kind == metascan.KindTable {
				rule = RuleRequiredFieldAdded
			}
			r.add(rule, Change{Action: Added, Object: ObjectField, Dataset: id, Name: nf.Name, New: describeField(nf)})
			continue
		}
		field := func(rule Rule, attr, ov, nv string) {
			r.add(rule, Change{Action: Modified, Object: ObjectField, Dataset: id, Name: nf.Name, Attribute: attr, Old: ov, New: nv})
		}
		if of.Type != nf.Type {
			rule := RuleFieldTypeChanged
			if widens(of.Type, nf.Type) {
				rule = RuleFieldTypeWidened
			}
			field(rule, "type", of.Type, nf.Type)
		}
		if of.Nullable != nf.Nullable {
			rule := RuleFieldMadeRequired
			if nf.Nullable {
				rule = RuleFieldMadeNullable
			}
			field(rule, "nullable", strconv.FormatBool(of.Nullable), strconv.FormatBool(nf.Nullable))
		}
		if !equalPtr(of.Default, nf.Default) {
			rule := RuleFieldDefaultChanged
			// Writers that relied on the default of a NOT NULL column now fail.
			if nf.Default == nil && !nf.Nullable {
				rule = RuleRequiredDefaultDropped
			}
			field(rule, "default", deref(of.Default), deref(nf.Default))
		}
		if of.Description != nf.Description {
			field(RuleDescriptionChanged, "description", of.Description, nf.Description)
		}
	}
}

func (r *Report) compareForeignKeys(id string, o, n metascan.Dataset) {
	om := byName(o.ForeignKeys, func(fk metascan.ForeignKey) string { return fk.Name })
	nm := byName(n.ForeignKeys, func(fk metascan.ForeignKey) string { return fk.Name })
	renamed := renames(om, nm, describeFK)
	for _, name := range sortedNames(om, nm) {
		of, inOld := om[name]
		nf, inNew := nm[name]
		c := Change{Object: ObjectForeignKey, Dataset: id, Name: name}
		switch {
		case !inNew:
			if newName, ok := renamed[name]; ok {
				r.add(RuleForeignKeyRenamed, renameOf(c, newName))
				continue
			}
			c.Action, c.Old = Removed, describeFK(of)
			r.add(RuleForeignKeyRemoved, c)
		case !inOld:
			if isRenameTarget(renamed, name) {
				continue
			}
			rule := RuleForeignKeyAdded
			if onlyNewOptionalFields(nf.Columns, o, n) {
				rule = RuleForeignKeyOnNewField
			}
			c.Action, c.New = Added, describeFK(nf)
			r.add(rule, c)
		case describeFK(of) != describeFK(nf):
			c.Action, c.Old, c.New = Modified, describeFK(of), describeFK(nf)
			r.add(RuleForeignKeyChanged, c)
		}
	}
}

func (r *Report) compareIndexes(id string, o, n []metascan.Index) {
	om := byName(o, func(ix metascan.Index) string { return ix.Name })
	nm := byName(n, func(ix metascan.Index) string { return ix.Name })
	renamed := renames(om, nm, describeIndex)
	for _, name := range sortedNames(om, nm) {
		oi, inOld := om[name]
		ni, inNew := nm[name]
		c := Change{Object: ObjectIndex, Dataset: id, Name: name}
		rule := RuleIndexChanged
		switch {
		case ni.Unique:
			rule = RuleUniqueIndexAdded
		case oi.Unique:
			// Upserts that name the columns (ON CONFLICT) need the index.
			rule = RuleUniqueIndexRemoved
		}
		switch {
		case !inNew:
			if newName, ok := renamed[name]; ok {
				r.add(RuleIndexRenamed, renameOf(c, newName))
				continue
			}
			c.Action, c.Old = Removed, describeIndex(oi)
		case !inOld:
			if isRenameTarget(renamed, name) {
				continue
			}
			c.Action, c.New = Added, describeIndex(ni)
		case describeIndex(oi) != describeIndex(ni):
			c.Action, c.Old, c.New = Modified, describeIndex(oi), describeIndex(ni)
		default:
			continue
		}
		r.add(rule, c)
	}
}

func (r *Report) compareTopic(id string, o, n *metascan.Topic) {
	if o == nil && n == nil {
		return
	}
	var ot, nt metascan.Topic
	if o != nil {
		ot = *o
	}
	if n != nil {
		nt = *n
	}
	if ot.Partitions != nt.Partitions {
		r.add(RuleTopicPartitionsChanged, Change{Action: Modified, Object: ObjectTopic, Dataset: id, Attribute: "partitions", Old: strconv.Itoa(ot.Partitions), New: strconv.Itoa(nt.Partitions)})
	}
	if ot.ReplicationFactor != nt.ReplicationFactor {
		rule := RuleTopicReplicationChanged
		if nt.ReplicationFactor < ot.ReplicationFactor {
			rule = RuleTopicReplicationReduced
		}
		r.add(rule, Change{Action: Modified, Object: ObjectTopic, Dataset: id, Attribute: "replication_factor", Old: strconv.Itoa(ot.ReplicationFactor), New: strconv.Itoa(nt.ReplicationFactor)})
	}
	r.compareMap(id, ObjectConfig, ot.Configs, nt.Configs, configRule)
}

func (r *Report) compareMap(id string, obj Object, o, n map[string]string, rule func(name, before, after string) Rule) {
	for _, k := range sortedNames(o, n) {
		ov, inOld := o[k]
		nv, inNew := n[k]
		c := Change{Action: Modified, Object: obj, Dataset: id, Name: k, Old: ov, New: nv}
		switch {
		case !inNew:
			c.Action = Removed
		case !inOld:
			c.Action = Added
		case ov == nv:
			continue
		}
		r.add(rule(k, ov, nv), c)
	}
}

// renames pairs items that exist only in the old map with items of the same
// definition that exist only in the new one, as old name to new name.
func renames[T any](o, n map[string]T, describe func(T) string) map[string]string {
	added := map[string][]string{}
	for _, name := range sortedNames(n, nil) {
		if _, existed := o[name]; !existed {
			d := describe(n[name])
			added[d] = append(added[d], name)
		}
	}
	pairs := map[string]string{}
	for _, name := range sortedNames(o, nil) {
		if _, kept := n[name]; kept {
			continue
		}
		if d := describe(o[name]); len(added[d]) > 0 {
			pairs[name] = added[d][0]
			added[d] = added[d][1:]
		}
	}
	return pairs
}

func isRenameTarget(renamed map[string]string, name string) bool {
	for _, target := range renamed {
		if target == name {
			return true
		}
	}
	return false
}

func renameOf(c Change, newName string) Change {
	c.Action, c.Attribute, c.Old, c.New = Modified, "name", c.Name, newName
	return c
}

func index(ds []metascan.Dataset) map[key]metascan.Dataset {
	m := make(map[key]metascan.Dataset, len(ds))
	for _, d := range ds {
		m[key{d.Namespace, d.Name}] = d
	}
	return m
}

func sortedKeys(a, b map[key]metascan.Dataset) []key {
	ks := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			ks = append(ks, k)
		}
	}
	slices.SortFunc(ks, func(x, y key) int { return cmp.Or(cmp.Compare(x.ns, y.ns), cmp.Compare(x.name, y.name)) })
	return ks
}

func byName[T any](items []T, name func(T) string) map[string]T {
	m := make(map[string]T, len(items))
	for _, it := range items {
		m[name(it)] = it
	}
	return m
}

func sortedNames[V any](a, b map[string]V) []string {
	ks := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			ks = append(ks, k)
		}
	}
	slices.Sort(ks)
	return ks
}

func describeField(f metascan.Field) string {
	s := f.Type
	if !f.Nullable {
		s += " not null"
	}
	if f.Default != nil {
		s += " default " + *f.Default
	}
	return s
}

func describeFK(fk metascan.ForeignKey) string {
	return fmt.Sprintf("(%s) -> %s(%s)", list(fk.Columns), fk.ReferencedDataset, list(fk.ReferencedColumns))
}

func describeIndex(ix metascan.Index) string {
	var b strings.Builder
	if ix.Unique {
		b.WriteString("unique ")
	}
	if ix.Method != "" {
		b.WriteString(ix.Method + " ")
	}
	b.WriteString("(" + list(ix.Columns) + ")")
	if ix.Predicate != "" {
		b.WriteString(" where " + ix.Predicate)
	}
	return b.String()
}

func list(s []string) string { return strings.Join(s, ", ") }

func equalPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
