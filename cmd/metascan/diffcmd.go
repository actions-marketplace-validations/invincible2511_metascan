package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/invincible2511/metascan"
	"github.com/invincible2511/metascan/diff"
)

type diffConfig struct {
	oldPath, newPath string
	format           string
	failOn           string
	allow            string
	allowTemplate    bool
}

func validFailOn(v string) bool {
	return v == "breaking" || v == "risky" || v == "any" || v == "none"
}

func validFormat(v string) bool { return v == "text" || v == "json" || v == "markdown" }

// failing returns the changes that make the command exit with status 1.
func failing(r diff.Report, failOn string) []diff.Change {
	var out []diff.Change
	for _, c := range r.Changes {
		breaking, risky := c.Severity == diff.SeverityBreaking, c.Severity == diff.SeverityRisky
		if c.Allowed == "" && (failOn == "any" || breaking && failOn != "none" || risky && failOn == "risky") {
			out = append(out, c)
		}
	}
	return out
}

func writeAllowTemplate(w io.Writer, changes []diff.Change) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(diff.NewAllowList(changes))
}

func parseDiff(args []string, stderr io.Writer) (diffConfig, error) {
	var cfg diffConfig
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "Usage: metascan diff [flags] OLD.json NEW.json\n\n"+
			"Exit status is 0 when no change matches --fail-on, 1 when one does, 2 on error.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	asJSON := fs.Bool("json", false, "same as --format json")
	fs.StringVar(&cfg.format, "format", "text", "report format: text, json or markdown")
	fs.StringVar(&cfg.failOn, "fail-on", "breaking", "exit 1 on: breaking, risky (or breaking), any or none")
	fs.StringVar(&cfg.allow, "allow", "", "JSON file of reviewed changes that do not count for --fail-on")
	fs.BoolVar(&cfg.allowTemplate, "allow-template", false, "print an allow file for the changes that fail, instead of the report")

	positional, err := parseArgs(fs, args)
	if err != nil {
		return cfg, err
	}
	if len(positional) != 2 {
		return cfg, fmt.Errorf("diff: want 2 snapshot files, got %d", len(positional))
	}
	cfg.oldPath, cfg.newPath = positional[0], positional[1]
	if !validFailOn(cfg.failOn) {
		return cfg, fmt.Errorf("diff: --fail-on must be breaking, risky, any or none, not %q", cfg.failOn)
	}
	if *asJSON {
		cfg.format = "json"
	}
	if !validFormat(cfg.format) {
		return cfg, fmt.Errorf("diff: --format must be text, json or markdown, not %q", cfg.format)
	}
	return cfg, nil
}

func runDiff(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseDiff(args, stderr)
	if err != nil {
		return fail(stderr, err)
	}
	before, err := metascan.ReadFile(cfg.oldPath)
	if err != nil {
		return fail(stderr, err)
	}
	after, err := metascan.ReadFile(cfg.newPath)
	if err != nil {
		return fail(stderr, err)
	}
	if before.Source.Type != after.Source.Type {
		fmt.Fprintf(stderr, "metascan: warning: comparing %s snapshot with %s snapshot\n", before.Source.Type, after.Source.Type)
	}

	report := diff.Compare(before, after)
	if cfg.allow != "" {
		allowed, err := diff.ReadAllowFile(cfg.allow)
		if err != nil {
			return fail(stderr, err)
		}
		for _, w := range report.Apply(allowed, time.Now()) {
			fmt.Fprintf(stderr, "metascan: warning: %s\n", w)
		}
	}
	switch {
	case cfg.allowTemplate:
		err = writeAllowTemplate(stdout, failing(report, cfg.failOn))
	case cfg.format == "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(struct {
			Breaking bool `json:"breaking"`
			diff.Report
		}{report.HasBreaking(), report})
	case cfg.format == "markdown":
		err = report.WriteMarkdown(stdout)
	default:
		err = report.WriteText(stdout)
	}
	if err != nil {
		return fail(stderr, err)
	}

	if len(failing(report, cfg.failOn)) > 0 {
		return exitChanges
	}
	return exitOK
}
