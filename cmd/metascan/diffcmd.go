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

	positional, err := parseArgs(fs, args)
	if err != nil {
		return cfg, err
	}
	if len(positional) != 2 {
		return cfg, fmt.Errorf("diff: want 2 snapshot files, got %d", len(positional))
	}
	cfg.oldPath, cfg.newPath = positional[0], positional[1]
	switch cfg.failOn {
	case "breaking", "risky", "any", "none":
	default:
		return cfg, fmt.Errorf("diff: --fail-on must be breaking, risky, any or none, not %q", cfg.failOn)
	}
	if *asJSON {
		cfg.format = "json"
	}
	switch cfg.format {
	case "text", "json", "markdown":
	default:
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
	switch cfg.format {
	case "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(struct {
			Breaking bool `json:"breaking"`
			diff.Report
		}{report.HasBreaking(), report})
	case "markdown":
		err = report.WriteMarkdown(stdout)
	default:
		err = report.WriteText(stdout)
	}
	if err != nil {
		return fail(stderr, err)
	}

	switch {
	case cfg.failOn == "breaking" && report.HasBreaking(),
		cfg.failOn == "risky" && report.BreakingCount()+report.RiskyCount() > 0,
		cfg.failOn == "any" && len(report.Changes) > report.AllowedCount():
		return exitChanges
	}
	return exitOK
}
