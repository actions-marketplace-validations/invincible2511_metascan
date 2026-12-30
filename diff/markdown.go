package diff

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// WriteMarkdown writes the report as GitHub-flavoured Markdown, for a job
// summary or a pull request comment. Safe changes are folded away.
func (r Report) WriteMarkdown(w io.Writer) error {
	bw := bufio.NewWriter(w)
	if len(r.Changes) == 0 {
		fmt.Fprintln(bw, "**metascan:** no schema changes.")
		return bw.Flush()
	}
	fmt.Fprintf(bw, "**metascan:** %s\n", r.summary())

	var shown, allowed, safe []Change
	for _, sev := range []Severity{SeverityBreaking, SeverityRisky, SeveritySafe} {
		for _, c := range r.Changes {
			switch {
			case c.Severity != sev:
			case c.Allowed != "":
				allowed = append(allowed, c)
			case sev == SeveritySafe:
				safe = append(safe, c)
			default:
				shown = append(shown, c)
			}
		}
	}
	if len(shown) > 0 {
		fmt.Fprint(bw, "\n| Level | Dataset | Change | Rule |\n|---|---|---|---|\n")
		for _, c := range shown {
			fmt.Fprintf(bw, "| **%s** | %s | %s | %s |\n", c.Severity, code(c.Dataset), code(c.describe()), code(string(c.Rule)))
		}
		fmt.Fprint(bw, "\nHow to make these changes safely:\n\n")
		for _, rule := range r.advice() {
			fmt.Fprintf(bw, "- %s: %s\n", code(string(rule)), rule.Explain().Safely)
		}
	}
	if len(allowed) > 0 {
		fmt.Fprint(bw, "\n| Allowed | Change | Rule | Reason |\n|---|---|---|---|\n")
		for _, c := range allowed {
			fmt.Fprintf(bw, "| %s | %s | %s | %s |\n", code(c.Dataset), code(c.describe()), code(string(c.Rule)), code(c.Allowed))
		}
	}
	if len(safe) > 0 {
		fmt.Fprintf(bw, "\n<details><summary>%s</summary>\n\n| Dataset | Change | Rule |\n|---|---|---|\n", plural(len(safe), "safe change"))
		for _, c := range safe {
			fmt.Fprintf(bw, "| %s | %s | %s |\n", code(c.Dataset), code(c.describe()), code(string(c.Rule)))
		}
		fmt.Fprint(bw, "\n</details>\n")
	}
	return bw.Flush()
}

var cellEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "|", "&#124;", "`", "&#96;", "*", "&#42;", "_", "&#95;", "[", "&#91;", "@", "&#64;", "\\", "&#92;", "~", "&#126;", "\r", "", "\n", " ")

// MarkdownCode formats text from a file or a database as inline code.
func MarkdownCode(s string) string { return code(s) }

// code formats database text as inline code. It uses HTML with entities
// because names, defaults and comments can hold pipes, backticks and markup.
func code(s string) string { return "<code>" + cellEscaper.Replace(s) + "</code>" }
