package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/invincible2511/metascan"
	"github.com/invincible2511/metascan/diff"
)

type checkConfig struct {
	config        string
	names         []string
	base          string
	update        bool
	failOn        string
	format        string
	summaryFile   string
	allowTemplate bool
	timeout       time.Duration
}

func parseCheck(args []string, stderr io.Writer) (checkConfig, error) {
	var cfg checkConfig
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "Usage: metascan check [flags] [SOURCE ...]\n\n"+
			"Compares the live sources in "+defaultConfig+" with their snapshots.\n"+
			"Exit status is 0 when no change matches --fail-on, 1 when one does, 2 on error.\n"+
			"With --base, it is also 1 when the snapshot in this checkout is out of date.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	fs.StringVar(&cfg.config, "config", defaultConfig, "configuration file")
	fs.StringVar(&cfg.base, "base", "", "compare with the snapshot in another commit instead of this checkout: where this branch left the given branch, for example origin/main, or exactly the given tag or commit (FETCH_HEAD counts as a commit)")
	fs.BoolVar(&cfg.update, "update", false, "write the snapshots instead of checking")
	fs.StringVar(&cfg.failOn, "fail-on", "", "exit 1 on: breaking, risky (or breaking), any or none (default fail_on in the configuration, or breaking)")
	asJSON := fs.Bool("json", false, "same as --format json")
	fs.StringVar(&cfg.format, "format", "text", "report format: text, json or markdown")
	fs.StringVar(&cfg.summaryFile, "summary-file", "", "also append a markdown report to this file, for example $GITHUB_STEP_SUMMARY")
	fs.BoolVar(&cfg.allowTemplate, "allow-template", false, "print allow entries for the changes that fail, instead of the report")
	fs.DurationVar(&cfg.timeout, "timeout", 5*time.Minute, "overall timeout")

	var err error
	if cfg.names, err = parseArgs(fs, args); err != nil {
		return cfg, err
	}
	if *asJSON {
		cfg.format = "json"
	}
	if cfg.update {
		var conflict string
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "update" && f.Name != "config" && f.Name != "timeout" {
				conflict = f.Name
			}
		})
		if conflict != "" {
			return cfg, fmt.Errorf("check: --update cannot be used with --%s", conflict)
		}
	}
	if cfg.failOn != "" && !validFailOn(cfg.failOn) {
		return cfg, fmt.Errorf("check: --fail-on must be breaking, risky, any or none, not %q", cfg.failOn)
	}
	if !validFormat(cfg.format) {
		return cfg, fmt.Errorf("check: --format must be text, json or markdown, not %q", cfg.format)
	}
	if cfg.timeout <= 0 {
		return cfg, errors.New("check: --timeout must be positive")
	}
	return cfg, nil
}

// result is the outcome for one source.
type result struct {
	source   sourceConfig
	report   diff.Report
	warnings []string
	// stale is set when the snapshot in this checkout does not match the
	// live source.
	stale bool
	err   error
}

func (r *result) warn(format string, args ...any) {
	r.warnings = append(r.warnings, fmt.Sprintf(format, args...))
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseCheck(args, stderr)
	if err != nil {
		return fail(stderr, err)
	}
	file, err := readConfig(cfg.config)
	if err != nil {
		return fail(stderr, err)
	}
	sources, err := file.pick(cfg.names)
	if err != nil {
		return fail(stderr, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()

	if cfg.update {
		return updateSnapshots(ctx, file, sources, stderr)
	}

	failOn := cmp.Or(cfg.failOn, file.FailOn, "breaking")
	c := checker{file: file, failOn: failOn}
	var warnings []string
	if cfg.base != "" {
		if warnings, err = c.openBase(ctx, cfg, sources); err != nil {
			return fail(stderr, err)
		}
	}
	results := eachSource(sources, func(s sourceConfig) result { return c.check(ctx, s) })
	code := exitOK
	for _, w := range warnings {
		fmt.Fprintf(stderr, "metascan: warning: %s\n", w)
	}
	for i := range results {
		r := &results[i]
		for _, w := range r.warnings {
			fmt.Fprintf(stderr, "metascan: warning: %s: %s\n", r.source.Name, w)
		}
		switch {
		case r.err != nil:
			r.err = fmt.Errorf("%s: %w", r.source.Name, r.err)
			code = fail(stderr, r.err)
		case code == exitOK && (len(failing(r.report, failOn)) > 0 || c.failsStale(*r)):
			code = exitChanges
		}
	}

	if cfg.allowTemplate {
		err = writeAllowTemplates(stdout, stderr, results, failOn)
	} else {
		err = writeResults(stdout, warnings, results, cfg.format)
	}
	if err == nil && cfg.summaryFile != "" {
		err = appendSummary(cfg.summaryFile, warnings, results)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return code
}

// eachSource runs f for all sources at the same time, so that one that does
// not answer cannot use up the time of the others.
func eachSource[T any](sources []sourceConfig, f func(sourceConfig) T) []T {
	out := make([]T, len(sources))
	var wg sync.WaitGroup
	for i, s := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = f(s)
		}()
	}
	wg.Wait()
	return out
}

type checker struct {
	file   config
	failOn string
	base   *gitBase
	// baseFile is the configuration in the base commit, if it has one.
	baseFile *config
}

// openBase prepares the comparison with another commit. People review changes
// to metascan.json, so a weaker configuration is allowed, but never unnoticed.
func (c *checker) openBase(ctx context.Context, cfg checkConfig, sources []sourceConfig) (warnings []string, err error) {
	b, note, err := openBase(ctx, c.file.dir, cfg.base)
	if err != nil {
		return nil, err
	}
	if note != "" {
		warnings = append(warnings, note)
	}
	c.base = &b
	if c.baseFile, err = b.config(ctx, cfg.config); err != nil {
		return nil, err
	}
	if c.baseFile == nil {
		return append(warnings, fmt.Sprintf("%s has no %s to compare with. If you moved that file, breaking changes may go unnoticed in this check", cfg.base, filepath.ToSlash(cfg.config))), nil
	}
	levels := []string{"none", "breaking", "risky", "any"}
	was, now := cmp.Or(c.baseFile.FailOn, "breaking"), cmp.Or(c.file.FailOn, "breaking")
	if cfg.failOn == "" && slices.Index(levels, now) < slices.Index(levels, was) {
		warnings = append(warnings, fmt.Sprintf("fail_on is %s here and %s on %s", now, was, cfg.base))
	}
	kept := map[string]bool{}
	for _, s := range sources {
		old, ok := c.baseFile.counterpart(s)
		if !ok {
			continue
		}
		kept[old.Name] = true
		if s.AllowStale && !old.AllowStale {
			warnings = append(warnings, fmt.Sprintf("source %s has allow_stale_snapshot here and not on %s", s.Name, cfg.base))
		}
	}
	if len(cfg.names) == 0 {
		for _, old := range c.baseFile.Sources {
			if !kept[old.Name] {
				warnings = append(warnings, fmt.Sprintf("source %s is no longer checked, but it is on %s", old.Name, cfg.base))
			}
		}
	}
	return warnings, nil
}

// failsStale reports whether the snapshot in this checkout fails the check.
// Once an outdated snapshot is on the target branch, later changes to what it
// lacks go unnoticed.
func (c checker) failsStale(r result) bool {
	return c.base != nil && r.stale && !r.source.AllowStale && c.failOn != "none"
}

func (c checker) check(ctx context.Context, s sourceConfig) result {
	r := result{source: s}
	r.err = c.compare(ctx, s, &r)
	return r
}

func (c checker) compare(ctx context.Context, s sourceConfig, r *result) error {
	committed, readErr := metascan.ReadFile(c.file.path(s.Snapshot))
	if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
		return readErr
	}
	before, found, err := c.fromBase(ctx, s)
	if err != nil {
		return err
	}
	if !found {
		if readErr != nil {
			return withHint(fmt.Errorf("no snapshot at %s", s.Snapshot),
				`Run "metascan check --update" to create it, then commit it.`)
		}
		before = committed
		if c.base != nil {
			r.warn("%s has no %s to compare with, so the file in this checkout is used", c.base.ref, s.Snapshot)
		}
	}
	if before.Source.Type != s.Type {
		err := fmt.Errorf("%s holds a %s snapshot, but the source is %s", s.Snapshot, before.Source.Type, s.Type)
		if found {
			err = withHint(err, repairHint)
		}
		return err
	}

	var allowed diff.AllowList
	if s.Allow != "" {
		if allowed, err = diff.ReadAllowFile(c.file.path(s.Allow)); err != nil {
			return err
		}
	}
	live, err := extractSource(ctx, s)
	if err != nil {
		return err
	}
	r.report = diff.Compare(before, live)
	r.warnings = append(r.warnings, r.report.Apply(allowed, time.Now())...)
	r.stale = readErr != nil || len(diff.Compare(committed, live).Changes) > 0
	switch {
	case len(live.Datasets) == 0 && len(before.Datasets) > 0:
		r.warn("the live source is empty. Did the migrations run?")
	case c.failsStale(*r):
		r.warn(`%s does not match the live source, which fails the check. Run "metascan check --update" and commit the file`, s.Snapshot)
	case r.stale:
		r.warn(`%s does not match the live source. When the changes are intended, run "metascan check --update" and commit the file`, s.Snapshot)
	}
	return nil
}

// fromBase reads the snapshot of s from the base commit, at the path that the
// configuration there gives, so that moving the file does not hide a change.
func (c checker) fromBase(ctx context.Context, s sourceConfig) (metascan.Catalog, bool, error) {
	if c.base == nil {
		return metascan.Catalog{}, false, nil
	}
	path, expected := c.file.path(s.Snapshot), false
	if c.baseFile != nil {
		var old sourceConfig
		if old, expected = c.baseFile.counterpart(s); expected {
			path = c.baseFile.path(old.Snapshot)
		}
	}
	cat, found, err := c.base.snapshot(ctx, path)
	if err == nil && !found && expected {
		err = withHint(fmt.Errorf("%s names the snapshot %s, but git has no such file there", c.base.ref, filepath.ToSlash(path)),
			"Check upper and lower case, and that the file is committed to this repository and not to a submodule.\n"+
				"To add a missing snapshot, check once without --base (base: none in the GitHub Action).")
	}
	return cat, found, err
}

func extractSource(ctx context.Context, s sourceConfig) (metascan.Catalog, error) {
	conn, err := s.connection(os.Getenv)
	if err != nil {
		return metascan.Catalog{}, err
	}
	cat, err := newConnector(conn).Extract(ctx)
	// The file is committed, so it must only change when the schema does.
	cat.ExtractedAt = time.Time{}
	return cat, err
}

// updateSnapshots reads every source before it writes any file, so that a
// failure does not leave some snapshots new and others old.
func updateSnapshots(ctx context.Context, file config, sources []sourceConfig, stderr io.Writer) int {
	before := make([]*metascan.Catalog, len(sources))
	for i, s := range sources {
		old, err := metascan.ReadFile(file.path(s.Snapshot))
		switch {
		case err == nil:
			before[i] = &old
		case !errors.Is(err, fs.ErrNotExist):
			return fail(stderr, withHint(fmt.Errorf("%s: will not replace a file that is not a snapshot: %w", s.Name, err),
				"Check the path. If it is a damaged snapshot, delete it first."))
		}
	}
	type extracted struct {
		cat metascan.Catalog
		err error
	}
	live := eachSource(sources, func(s sourceConfig) extracted {
		cat, err := extractSource(ctx, s)
		return extracted{cat, err}
	})
	code := exitOK
	for i, s := range sources {
		switch {
		case live[i].err != nil:
			code = fail(stderr, fmt.Errorf("%s: %w", s.Name, live[i].err))
		case len(live[i].cat.Datasets) > 0:
		case before[i] != nil && len(before[i].Datasets) > 0:
			code = fail(stderr, withHint(fmt.Errorf("%s: will not replace %s, because the live source is empty", s.Name, s.Snapshot),
				"Did the migrations run? If everything was removed on purpose, delete the file first."))
		default:
			fmt.Fprintf(stderr, "metascan: warning: %s: the live source is empty. Did the migrations run?\n", s.Name)
		}
	}
	if code != exitOK {
		return code
	}
	for i, s := range sources {
		path := file.path(s.Snapshot)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fail(stderr, err)
		}
		if err := metascan.WriteFile(path, live[i].cat); err != nil {
			return fail(stderr, err)
		}
		what := "new snapshot"
		if before[i] != nil {
			r := diff.Compare(*before[i], live[i].cat)
			what = fmt.Sprintf("changes: %d, breaking: %d, risky: %d", len(r.Changes), r.BreakingCount(), r.RiskyCount())
		}
		fmt.Fprintf(stderr, "%s: wrote %s with %d datasets (%s)\n", s.Name, s.Snapshot, len(live[i].cat.Datasets), what)
	}
	return exitOK
}

func writeAllowTemplates(stdout, stderr io.Writer, results []result, failOn string) error {
	var failed []result
	var names []string
	for _, r := range results {
		if r.err == nil && len(failing(r.report, failOn)) > 0 {
			failed = append(failed, r)
			names = append(names, r.source.Name)
		}
	}
	switch len(failed) {
	case 0:
		return nil
	case 1:
	default:
		return withHint(fmt.Errorf("--allow-template: more than one source fails (%s)", strings.Join(names, ", ")),
			"Each source has its own allow file. Name one: metascan check --allow-template "+names[0])
	}
	r := failed[0]
	if r.source.Allow == "" {
		fmt.Fprintf(stderr, "%s: save this as a new file, fill in the reasons, and name the file as \"allow\" of this source\n", r.source.Name)
	} else {
		fmt.Fprintf(stderr, "%s: add these entries to %s and fill in the reasons\n", r.source.Name, r.source.Allow)
	}
	return writeAllowTemplate(stdout, failing(r.report, failOn))
}

func writeResults(w io.Writer, warnings []string, results []result, format string) error {
	switch format {
	case "json":
		return writeResultsJSON(w, warnings, results)
	case "markdown":
		return writeResultsMarkdown(w, warnings, results)
	}
	for i, r := range results {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "== %s (%s)\n", r.source.Name, r.source.Snapshot)
		if r.err != nil {
			fmt.Fprintln(w, "Not checked, see the error.")
			continue
		}
		if err := r.report.WriteText(w); err != nil {
			return err
		}
	}
	return nil
}

func writeResultsJSON(w io.Writer, warnings []string, results []result) error {
	type source struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Snapshot string `json:"snapshot"`
		// Error is set when the source could not be checked.
		Error    string   `json:"error,omitempty"`
		Warnings []string `json:"warnings,omitempty"`
		// Stale is set when the snapshot in this checkout is out of date.
		Stale    bool          `json:"stale"`
		Breaking bool          `json:"breaking"`
		Changes  []diff.Change `json:"changes"`
	}
	out := struct {
		Breaking bool     `json:"breaking"`
		Warnings []string `json:"warnings,omitempty"`
		Sources  []source `json:"sources"`
	}{Warnings: warnings, Sources: []source{}}
	for _, r := range results {
		s := source{Name: r.source.Name, Type: r.source.Type, Snapshot: r.source.Snapshot, Warnings: r.warnings, Stale: r.stale, Breaking: r.report.HasBreaking(), Changes: r.report.Changes}
		if r.err != nil {
			s.Error, s.Changes = r.err.Error(), []diff.Change{}
		}
		out.Breaking = out.Breaking || s.Breaking
		out.Sources = append(out.Sources, s)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func writeResultsMarkdown(w io.Writer, warnings []string, results []result) error {
	writeWarnings := func(list []string) {
		for _, text := range list {
			fmt.Fprintf(w, "> **Warning:** %s\n\n", diff.MarkdownCode(text))
		}
	}
	writeWarnings(warnings)
	for i, r := range results {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "### %s\n\n", diff.MarkdownCode(r.source.Name))
		writeWarnings(r.warnings)
		if r.err != nil {
			fmt.Fprintln(w, "**metascan:** not checked, see the error in the log.")
			continue
		}
		if err := r.report.WriteMarkdown(w); err != nil {
			return err
		}
	}
	return nil
}

func appendSummary(path string, warnings []string, results []result) error {
	var buf bytes.Buffer
	if err := writeResultsMarkdown(&buf, warnings, results); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(buf.Bytes())
	return errors.Join(err, f.Close())
}
