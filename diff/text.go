package diff

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// WriteText writes a human-readable report grouped by dataset, followed by
// advice for each rule that makes a change breaking or risky.
func (r Report) WriteText(w io.Writer) error {
	bw := bufio.NewWriter(w)
	if len(r.Changes) == 0 {
		fmt.Fprintln(bw, "No schema changes.")
		return bw.Flush()
	}
	fmt.Fprintln(bw, r.summary())
	current := ""
	for i, c := range r.Changes {
		if i == 0 || c.Dataset != current {
			current = c.Dataset
			fmt.Fprintf(bw, "\n%s\n", current)
		}
		fmt.Fprintf(bw, "  %s\n", c)
	}
	if rules := r.advice(); len(rules) > 0 {
		fmt.Fprint(bw, "\nHow to make these changes safely:\n")
		for _, rule := range rules {
			fmt.Fprintf(bw, "  %s: %s\n", rule, rule.Explain().Safely)
		}
	}
	return bw.Flush()
}

// String renders the change on one line, without the dataset name.
func (c Change) String() string {
	switch {
	case c.Allowed != "":
		return fmt.Sprintf("%s  [allowed %s: %s]", c.describe(), c.Rule, c.Allowed)
	case c.Severity == SeverityBreaking, c.Severity == SeverityRisky:
		return fmt.Sprintf("%s  [%s: %s]", c.describe(), c.Severity, c.Rule)
	}
	return c.describe()
}

func (c Change) describe() string {
	var b strings.Builder
	switch c.Action {
	case Added:
		b.WriteString("+ ")
	case Removed:
		b.WriteString("- ")
	default:
		b.WriteString("~ ")
	}
	b.WriteString(strings.ReplaceAll(string(c.Object), "_", " "))
	if c.Name != "" {
		b.WriteString(" " + c.Name)
	}
	switch {
	case c.Action == Added && c.New != "":
		b.WriteString(": " + c.New)
	case c.Action == Removed && c.Old != "":
		b.WriteString(": " + c.Old)
	case c.Action == Modified:
		b.WriteString(":")
		if c.Attribute != "" {
			b.WriteString(" " + c.Attribute)
		}
		b.WriteString(" " + orNone(c.Old) + " -> " + orNone(c.New))
	}
	return b.String()
}

func (r Report) summary() string {
	s := fmt.Sprintf("%s, %d breaking, %d risky", plural(len(r.Changes), "change"), r.BreakingCount(), r.RiskyCount())
	if n := r.AllowedCount(); n > 0 {
		s += fmt.Sprintf(", %d allowed", n)
	}
	return s
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
