package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/invincible2511/metascan/diff"
)

func runExplain(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("explain", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "Usage: metascan explain [RULE ...]\n\nExplains rules, or lists all of them.\n")
	}
	names, err := parseArgs(fs, args)
	if err != nil {
		return fail(stderr, err)
	}
	if len(names) == 0 {
		for _, sev := range []diff.Severity{diff.SeverityBreaking, diff.SeverityRisky, diff.SeveritySafe} {
			fmt.Fprintf(stdout, "%s\n", sev)
			for _, r := range diff.Rules() {
				if r.Severity() == sev {
					fmt.Fprintf(stdout, "  %-30s %s\n", r, r.Explain().Meaning)
				}
			}
		}
		return exitOK
	}
	for _, n := range names {
		if diff.Rule(n).Severity() == "" {
			return fail(stderr, withHint(fmt.Errorf("unknown rule %q", n), `Run "metascan explain" to list the rules.`))
		}
	}
	for i, n := range names {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		r := diff.Rule(n)
		e := r.Explain()
		fmt.Fprintf(stdout, "%s (%s)\n\n%s\n", r, r.Severity(), e.Meaning)
		if e.Affected != "" {
			fmt.Fprintf(stdout, "\nWho is affected:\n  %s\n", e.Affected)
		}
		if e.Safely != "" {
			fmt.Fprintf(stdout, "\nHow to do it safely:\n  %s\n", e.Safely)
		}
	}
	return exitOK
}
