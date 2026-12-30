package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/invincible2511/metascan"
	"github.com/invincible2511/metascan/diff"
)

var (
	idField   = metascan.Field{Name: "id", Type: "bigint", Position: 1}
	noteField = metascan.Field{Name: "note", Type: "text", Nullable: true, Position: 2}
	moreField = metascan.Field{Name: "more", Type: "text", Nullable: true, Position: 3}
)

const oneSource = `{"version":"1","sources":[{"name":"app","type":"postgres","snapshot":"schema/app.json","allow":"allow.json"}]}`

// project is a directory with a metascan.json and a fake live source.
type project struct {
	t   *testing.T
	dir string
}

func newProject(t *testing.T, config string) project {
	t.Helper()
	t.Setenv(dsnEnv, "x")
	p := project{t, t.TempDir()}
	writeConfig(t, p.dir, config)
	p.write("allow.json", `{"version":"1","allow":[]}`)
	return p
}

func (p project) write(name, content string) {
	p.t.Helper()
	path := filepath.Join(p.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p project) live(fields ...metascan.Field) {
	withConnector(p.t, fakeConnector{cat: snapshot(fields...)})
}

func (p project) check(args ...string) (code int, stdout, stderr string) {
	p.t.Helper()
	var out, errOut bytes.Buffer
	code = run(append([]string{"check", "--config", filepath.Join(p.dir, defaultConfig)}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func (p project) mustCheck(want int, args ...string) (stdout, stderr string) {
	p.t.Helper()
	code, stdout, stderr := p.check(args...)
	if code != want {
		p.t.Fatalf("check %q: exit code = %d, want %d\nstdout: %s\nstderr: %s", args, code, want, stdout, stderr)
	}
	return stdout, stderr
}

func (p project) git(args ...string) {
	p.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", p.dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		p.t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

func (p project) commit() {
	p.t.Helper()
	p.git("add", "-A")
	p.git("commit", "-q", "--allow-empty", "-m", "x")
}

func contains(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("got %q, want containing %q", got, w)
		}
	}
}

func TestCheckFirstUse(t *testing.T) {
	p := newProject(t, oneSource)
	p.live(idField, noteField)

	_, stderr := p.mustCheck(exitError)
	contains(t, stderr, "no snapshot at schema/app.json", "metascan check --update")

	_, stderr = p.mustCheck(exitOK, "--update")
	contains(t, stderr, "app: wrote schema/app.json with 1 datasets (new snapshot)")

	stdout, stderr := p.mustCheck(exitOK)
	contains(t, stdout, "== app (schema/app.json)", "No schema changes.")
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
}

func TestCheckChanges(t *testing.T) {
	p := newProject(t, oneSource)
	p.live(idField, noteField)
	p.mustCheck(exitOK, "--update")

	p.live(idField, noteField, moreField)
	stdout, stderr := p.mustCheck(exitOK)
	contains(t, stdout, "+ field more: text")
	contains(t, stderr, "does not match the live source")
	p.mustCheck(exitChanges, "--fail-on", "any")

	p.live(idField)
	stdout, _ = p.mustCheck(exitChanges)
	contains(t, stdout, "[breaking: field-removed]", diff.RuleFieldRemoved.Explain().Safely)
	p.mustCheck(exitOK, "--fail-on", "none")

	_, stderr = p.mustCheck(exitOK, "--update")
	contains(t, stderr, "changes: 1, breaking: 1, risky: 0")
	p.mustCheck(exitOK)
}

func TestCheckFailOnFromConfig(t *testing.T) {
	p := newProject(t, strings.Replace(oneSource, `"version":"1"`, `"version":"1","fail_on":"any"`, 1))
	p.live(idField)
	p.mustCheck(exitOK, "--update")
	p.live(idField, noteField)
	p.mustCheck(exitChanges)
	p.mustCheck(exitOK, "--fail-on", "breaking")
}

func TestCheckAllowTemplate(t *testing.T) {
	p := newProject(t, oneSource)
	p.live(idField, noteField)
	p.mustCheck(exitOK, "--update")
	p.live(idField, moreField)

	stdout, stderr := p.mustCheck(exitChanges, "--allow-template")
	contains(t, stderr, "add these entries to allow.json")
	var l diff.AllowList
	if err := json.Unmarshal([]byte(stdout), &l); err != nil || len(l.Allow) != 1 {
		t.Fatalf("template = %s (%v), want one entry", stdout, err)
	}

	p.write("allow.json", stdout)
	_, stderr = p.mustCheck(exitError)
	contains(t, stderr, "reason is required")

	p.write("allow.json", strings.Replace(stdout, `"reason": ""`, `"reason": "no readers left"`, 1))
	stdout, _ = p.mustCheck(exitOK)
	contains(t, stdout, "[allowed field-removed: no readers left]")
}

func TestCheckBase(t *testing.T) {
	p := newProject(t, oneSource)
	p.git("init", "-q", "-b", "main")
	p.live(idField, noteField)
	p.mustCheck(exitOK, "--update")
	p.commit()

	// A pull request drops a field and regenerates the snapshot.
	p.git("switch", "-q", "-c", "feature")
	p.live(idField)
	p.mustCheck(exitOK, "--update")
	p.commit()
	p.mustCheck(exitOK)
	stdout, stderr := p.mustCheck(exitChanges, "--base", "main")
	contains(t, stdout, "- field note: text  [breaking: field-removed]")
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing because the snapshot is up to date", stderr)
	}

	// Work that lands on main later is not reported as removed here.
	p.git("switch", "-q", "main")
	p.live(idField, noteField, moreField)
	p.mustCheck(exitOK, "--update")
	p.commit()
	p.git("switch", "-q", "feature")
	p.live(idField)
	stdout, _ = p.mustCheck(exitChanges, "--base", "main")
	contains(t, stdout, "1 change, 1 breaking")

	_, stderr = p.mustCheck(exitError, "--base", "origin/main")
	contains(t, stderr, `git has no "origin/main" here`, "git fetch --no-tags --depth=1 origin +refs/heads/main:refs/remotes/origin/main")
	_, stderr = p.mustCheck(exitError, "--base=--output=x")
	contains(t, stderr, "is not a branch, tag or commit")
}

func TestCheckBaseWithoutSharedHistory(t *testing.T) {
	p := newProject(t, oneSource)
	p.git("init", "-q", "-b", "main")
	p.live(idField, noteField)
	p.mustCheck(exitOK, "--update")
	p.commit()
	p.git("switch", "-q", "--orphan", "other")
	writeConfig(t, p.dir, oneSource)
	p.write("allow.json", `{"version":"1","allow":[]}`)
	p.live(idField)
	p.mustCheck(exitOK, "--update")
	p.commit()
	_, stderr := p.mustCheck(exitChanges, "--base", "main")
	contains(t, stderr, "git does not know where this branch left main")
}

func TestCheckBaseFirstUse(t *testing.T) {
	p := newProject(t, oneSource)
	p.git("init", "-q", "-b", "main")
	p.git("commit", "-q", "--allow-empty", "-m", "x")
	p.live(idField)
	p.mustCheck(exitOK, "--update")
	_, stderr := p.mustCheck(exitOK, "--base", "main")
	contains(t, stderr, "main has no schema/app.json to compare with", "If you moved that file")
}

func TestCheckBaseInSubdirectory(t *testing.T) {
	p := newProject(t, oneSource)
	p.git("init", "-q", "-b", "main")
	sub := project{t, filepath.Join(p.dir, "services", "app")}
	sub.write(defaultConfig, strings.Replace(oneSource, "schema/app.json", "../../schema/app.json", 1))
	sub.write("allow.json", `{"version":"1","allow":[]}`)
	sub.live(idField, noteField)
	sub.mustCheck(exitOK, "--update")
	p.commit()
	sub.live(idField)
	sub.mustCheck(exitOK, "--update")
	sub.mustCheck(exitChanges, "--base", "main")
}

func TestCheckBaseOutsideGit(t *testing.T) {
	p := newProject(t, oneSource)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(p.dir))
	p.live(idField)
	_, stderr := p.mustCheck(exitError, "--base", "main")
	contains(t, stderr, "not a git repository")
}

// onMain commits a snapshot with idField and noteField to main and switches to
// a new branch.
func onMain(t *testing.T, config string) project {
	t.Helper()
	p := newProject(t, config)
	p.git("init", "-q", "-b", "main")
	p.live(idField, noteField)
	p.mustCheck(exitOK, "--update")
	p.commit()
	p.git("switch", "-q", "-c", "feature")
	return p
}

func TestCheckBaseFindsMovedSnapshot(t *testing.T) {
	moved := strings.Replace(oneSource, "schema/app.json", "db/new.json", 1)
	for name, config := range map[string]string{
		"moved":                moved,
		"moved, name default":  strings.Replace(moved, `"name":"app",`, "", 1),
		"renamed, not moved":   strings.Replace(oneSource, `"name":"app"`, `"name":"other"`, 1),
		"configuration beside": oneSource,
	} {
		t.Run(name, func(t *testing.T) {
			base := oneSource
			if name == "moved, name default" {
				base = strings.Replace(oneSource, `"name":"app",`, "", 1)
			}
			p := onMain(t, base)
			if name != "configuration beside" {
				if err := os.Remove(filepath.Join(p.dir, "schema", "app.json")); err != nil {
					t.Fatal(err)
				}
			}
			writeConfig(t, p.dir, config)
			p.live(idField)
			p.mustCheck(exitOK, "--update")
			stdout, _ := p.mustCheck(exitChanges, "--base", "main")
			contains(t, stdout, "field-removed")
		})
	}
}

func TestCheckBaseWarnsAboutWeakerConfig(t *testing.T) {
	two := `{"version":"1","fail_on":"risky","sources":[
		{"name":"app","type":"postgres","dsn_env":"METASCAN_DSN","snapshot":"schema/app.json"},
		{"name":"second","type":"postgres","dsn_env":"METASCAN_DSN","snapshot":"schema/second.json"}]}`
	p := onMain(t, two)
	writeConfig(t, p.dir, `{"version":"1","fail_on":"none","sources":[{"name":"app","type":"postgres","snapshot":"schema/app.json"}]}`)
	summary := filepath.Join(p.dir, "summary.md")
	_, stderr := p.mustCheck(exitOK, "--base", "main", "--summary-file", summary)
	md, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{stderr, strings.ReplaceAll(string(md), "&#95;", "_")} {
		contains(t, out, "fail_on is none here and risky on main", "source second is no longer checked")
	}
	_, stderr = p.mustCheck(exitOK, "--base", "main", "--fail-on", "risky")
	if strings.Contains(stderr, "fail_on is") {
		t.Errorf("warns about fail_on although --fail-on wins: %s", stderr)
	}
}

func TestCheckBaseRepair(t *testing.T) {
	p := onMain(t, oneSource)
	p.git("switch", "-q", "main")
	writeConfig(t, p.dir, `{"version":"1","typo":1}`)
	p.commit()
	p.git("switch", "-q", "-c", "repair")
	writeConfig(t, p.dir, oneSource)
	p.live(idField, noteField)
	_, stderr := p.mustCheck(exitError, "--base", "main")
	contains(t, stderr, "metascan.json on main", `unknown field "typo"`, "base: none")
}

func TestCheckBaseBranchAndTag(t *testing.T) {
	p := onMain(t, oneSource)
	p.git("tag", "main")
	_, stderr := p.mustCheck(exitError, "--base", "main")
	contains(t, stderr, "is both a branch and a tag")
	p.mustCheck(exitOK, "--base", "refs/heads/main")
}

func TestCheckBaseSnapshotMissingThere(t *testing.T) {
	p := newProject(t, oneSource)
	p.git("init", "-q", "-b", "main")
	p.commit()
	p.live(idField)
	p.mustCheck(exitOK, "--update")
	_, stderr := p.mustCheck(exitError, "--base", "main")
	contains(t, stderr, "schema/app.json, but git has no such file there", "base: none")
}

func TestCheckBaseStaleSnapshotFails(t *testing.T) {
	p := onMain(t, oneSource)
	p.live(idField, noteField, moreField)
	stdout, stderr := p.mustCheck(exitChanges, "--base", "main", "--json")
	contains(t, stdout, `"stale": true`, `"breaking": false`)
	contains(t, stderr, "schema/app.json does not match the live source, which fails the check")
	_, stderr = p.mustCheck(exitOK, "--base", "main", "--fail-on", "none")
	if strings.Contains(stderr, "fails the check") {
		t.Errorf("says that it fails although it passes: %s", stderr)
	}
	p.mustCheck(exitOK)
	writeConfig(t, p.dir, strings.Replace(oneSource, `"name":"app"`, `"name":"app","allow_stale_snapshot":true`, 1))
	_, stderr = p.mustCheck(exitOK, "--base", "main")
	contains(t, stderr, "source app has allow_stale_snapshot here and not on main")
	p.mustCheck(exitOK, "--update")
	writeConfig(t, p.dir, oneSource)
	p.mustCheck(exitOK, "--base", "main")
}

func TestCheckBaseDeletedSnapshot(t *testing.T) {
	p := onMain(t, oneSource)
	if err := os.Remove(filepath.Join(p.dir, "schema", "app.json")); err != nil {
		t.Fatal(err)
	}
	p.live(idField)
	stdout, _ := p.mustCheck(exitChanges, "--base", "main")
	contains(t, stdout, "field-removed")
	p.live(idField, noteField)
	p.mustCheck(exitChanges, "--base", "main")
}

func TestCheckBaseTagIsExact(t *testing.T) {
	p := onMain(t, oneSource)
	p.live(idField, noteField, moreField)
	p.mustCheck(exitOK, "--update")
	p.commit()
	p.git("tag", "v1")
	p.git("switch", "-q", "main")
	p.live(idField, noteField)
	stdout, _ := p.mustCheck(exitChanges, "--base", "v1")
	contains(t, stdout, "- field more")
	p.mustCheck(exitOK, "--base", "feature")
}

func TestCheckBaseInsideGitHook(t *testing.T) {
	p := newProject(t, oneSource)
	p.git("init", "-q", "-b", "main")
	sub := project{t, filepath.Join(p.dir, "svc")}
	sub.write(defaultConfig, oneSource)
	sub.write("allow.json", `{"version":"1","allow":[]}`)
	sub.live(idField, noteField)
	sub.mustCheck(exitOK, "--update")
	p.commit()
	sub.live(idField)
	sub.mustCheck(exitOK, "--update")
	t.Setenv("GIT_DIR", filepath.Join(p.dir, ".git"))
	sub.mustCheck(exitChanges, "--base", "main")
}

func TestUpdateRefusesEmptySource(t *testing.T) {
	p := newProject(t, oneSource)
	p.live(idField)
	p.mustCheck(exitOK, "--update")
	withConnector(t, fakeConnector{cat: metascan.New("postgres")})
	_, stderr := p.mustCheck(exitError, "--update")
	contains(t, stderr, "will not replace schema/app.json, because the live source is empty")
	p.live(idField)
	p.mustCheck(exitOK, "--fail-on", "any")
}

func TestUpdateIsReproducible(t *testing.T) {
	p := newProject(t, oneSource)
	withConnector(t, fakeConnector{cat: metascan.New("postgres")})
	_, stderr := p.mustCheck(exitOK, "--update")
	contains(t, stderr, "Did the migrations run?")
	if got, _ := os.ReadFile(filepath.Join(p.dir, "schema", "app.json")); strings.Contains(string(got), "extracted_at") {
		t.Errorf("snapshot has a timestamp, so every update would change it: %s", got)
	}
}

// hanging answers only when the context ends.
type hanging struct{}

func (hanging) Name() string { return "hanging" }
func (hanging) Extract(ctx context.Context) (metascan.Catalog, error) {
	<-ctx.Done()
	return metascan.Catalog{}, ctx.Err()
}

func TestHangingSourceDoesNotStopTheOthers(t *testing.T) {
	p := newProject(t, twoSources)
	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{cat: snapshot(idField)}, "kafka": fakeConnector{cat: kafkaTopics(3)}})
	p.mustCheck(exitOK, "--update")
	bySource(t, map[string]metascan.Connector{"postgres": hanging{}, "kafka": contextAware{kafkaTopics(6)}})
	stdout, stderr := p.mustCheck(exitError, "--timeout", "300ms")
	contains(t, stdout, "topic-partitions-changed")
	contains(t, stderr, "app: context deadline exceeded", "--timeout")
}

// contextAware fails when it starts after the deadline.
type contextAware struct{ cat metascan.Catalog }

func (contextAware) Name() string { return "aware" }
func (c contextAware) Extract(ctx context.Context) (metascan.Catalog, error) {
	return c.cat, ctx.Err()
}

func TestErrorWinsOverBreaking(t *testing.T) {
	p := newProject(t, twoSources)
	topic, none := kafkaTopics(3), metascan.New("kafka")
	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{cat: snapshot(idField)}, "kafka": fakeConnector{cat: topic}})
	p.mustCheck(exitOK, "--update")
	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{err: errors.New("x")}, "kafka": fakeConnector{cat: none}})
	p.mustCheck(exitError)
	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{cat: metascan.New("postgres")}, "kafka": fakeConnector{err: errors.New("x")}})
	p.mustCheck(exitError)
	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{cat: metascan.New("postgres")}, "kafka": fakeConnector{cat: none}})
	stdout, stderr := p.mustCheck(exitError, "--allow-template")
	contains(t, stderr, "more than one source fails (app, events)")
	if stdout != "" {
		t.Errorf("printed a template for several sources: %s", stdout)
	}
}

func TestSummaryFileIsAppended(t *testing.T) {
	p := newProject(t, oneSource)
	p.live(idField)
	p.mustCheck(exitOK, "--update")
	p.write("summary.md", "earlier step\n")
	p.mustCheck(exitOK, "--summary-file", filepath.Join(p.dir, "summary.md"))
	got, _ := os.ReadFile(filepath.Join(p.dir, "summary.md"))
	contains(t, string(got), "earlier step\n", "no schema changes")
}

func TestConnectionStringIsNotPrinted(t *testing.T) {
	for typ, dsns := range map[string][]string{
		"postgres": {"postgres://u:secret@h:port/d", "user=u password = secret xx host=h", "jdbc:postgresql://h/d?user=u&password=secret"},
		"mysql":    {"mysql://root:secret@127.0.0.1/x", "root:secret/part@tcp(127.0.0.1:3306)"},
	} {
		for _, dsn := range dsns {
			p := newProject(t, `{"version":"1","sources":[{"type":"`+typ+`","snapshot":"a.json"}]}`)
			t.Setenv(dsnEnv, dsn)
			_, stderr := p.mustCheck(exitError, "--update")
			contains(t, stderr, "cannot parse the connection string", "connection string looks like")
			if strings.Contains(stderr, "secret") {
				t.Errorf("%s: error shows the password: %s", typ, stderr)
			}
		}
	}
}

func TestCheckEmptySource(t *testing.T) {
	p := newProject(t, oneSource)
	p.live(idField)
	p.mustCheck(exitOK, "--update")
	withConnector(t, fakeConnector{cat: metascan.New("postgres")})
	_, stderr := p.mustCheck(exitChanges)
	contains(t, stderr, "Did the migrations run?")
	if strings.Contains(stderr, "--update") {
		t.Errorf("suggests --update for an empty source: %s", stderr)
	}
}

func TestCheckWrongSnapshotType(t *testing.T) {
	p := newProject(t, oneSource)
	p.live(idField)
	p.write("schema/app.json", `{"schema_version":"1","source":{"type":"mysql"},"datasets":[]}`)
	_, stderr := p.mustCheck(exitError)
	contains(t, stderr, "holds a mysql snapshot, but the source is postgres")
}

const twoSources = `{"version":"1","sources":[
	{"name":"app","type":"postgres","snapshot":"app.json"},
	{"name":"events","type":"kafka","brokers":["b:1"],"snapshot":"events.json"}]}`

// bySource gives each source type its own connector.
func bySource(t *testing.T, connectors map[string]metascan.Connector) {
	t.Helper()
	orig := newConnector
	newConnector = func(cfg extractConfig) metascan.Connector { return connectors[cfg.source] }
	t.Cleanup(func() { newConnector = orig })
}

func kafkaTopics(partitions int) metascan.Catalog {
	c := metascan.New("kafka")
	c.Datasets = []metascan.Dataset{{Name: "orders", Kind: metascan.KindTopic, Topic: &metascan.Topic{Partitions: partitions}}}
	return c
}

func TestCheckSeveralSources(t *testing.T) {
	p := newProject(t, twoSources)
	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{cat: snapshot(idField, noteField)}, "kafka": fakeConnector{cat: kafkaTopics(3)}})
	p.mustCheck(exitOK, "--update")

	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{cat: snapshot(idField)}, "kafka": fakeConnector{cat: kafkaTopics(6)}})
	stdout, _ := p.mustCheck(exitChanges)
	contains(t, stdout, "== app (app.json)", "field-removed", "== events (events.json)", "topic-partitions-changed")
	stdout, _ = p.mustCheck(exitOK, "events")
	if strings.Contains(stdout, "== app") {
		t.Errorf("checked a source that was not named: %s", stdout)
	}
	_, stderr := p.mustCheck(exitError, "evnts")
	contains(t, stderr, `no source named "evnts" (have app, events)`)

	// One unreachable source does not hide the result of the other, and an
	// incomplete check never looks like a finished one.
	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{err: errors.New("connection refused")}, "kafka": fakeConnector{cat: kafkaTopics(6)}})
	summary := filepath.Join(p.dir, "summary.md")
	stdout, stderr = p.mustCheck(exitError, "--json", "--fail-on", "none", "--summary-file", summary)
	contains(t, stderr, "app: connection refused", "Check the host and port")
	var got struct {
		Breaking bool
		Sources  []struct {
			Name, Type, Snapshot, Error string
			Changes                     []diff.Change
		}
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if len(got.Sources) != 2 || got.Sources[0].Error == "" || got.Sources[0].Changes == nil || len(got.Sources[1].Changes) != 1 {
		t.Errorf("unexpected JSON: %s", stdout)
	}
	md, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, string(md), "### <code>app</code>", "not checked", "### <code>events</code>", "topic-partitions-changed")
}

func TestUpdateWritesAllOrNothing(t *testing.T) {
	p := newProject(t, twoSources)
	bySource(t, map[string]metascan.Connector{"postgres": fakeConnector{cat: snapshot(idField)}, "kafka": fakeConnector{err: errors.New("no route")}})
	p.mustCheck(exitError, "--update")
	if _, err := os.Stat(filepath.Join(p.dir, "app.json")); !os.IsNotExist(err) {
		t.Error("app.json was written although the other source failed")
	}
}

func TestUpdateKeepsOtherFiles(t *testing.T) {
	p := newProject(t, oneSource)
	p.live(idField)
	const other = `{"name":"my-package"}`
	p.write("schema/app.json", other)
	_, stderr := p.mustCheck(exitError, "--update")
	contains(t, stderr, "will not replace a file that is not a snapshot")
	if got, _ := os.ReadFile(filepath.Join(p.dir, "schema", "app.json")); string(got) != other {
		t.Errorf("file was changed to %s", got)
	}
}

func TestParseCheckRefuses(t *testing.T) {
	for want, args := range map[string][]string{
		"--update cannot be used with --base":           {"--update", "--base", "main"},
		"--update cannot be used with --allow-template": {"--update", "--allow-template"},
		"--fail-on must be":                             {"--fail-on", "x"},
		"--format must be":                              {"--format", "x"},
		"--timeout must be positive":                    {"--timeout", "0s"},
	} {
		if _, err := parseCheck(args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("parseCheck(%q) error = %v, want containing %q", args, err, want)
		}
	}
}

func TestDiffAllowTemplate(t *testing.T) {
	before, after := writeSnapshot(t, snapshot(idField, noteField)), writeSnapshot(t, snapshot(idField, moreField))
	var out, errOut bytes.Buffer
	if code := run([]string{"diff", "--allow-template", before, after}, &out, &errOut); code != exitChanges {
		t.Fatalf("exit code = %d (%s)", code, errOut.String())
	}
	contains(t, out.String(), `"rule": "field-removed"`, `"name": "note"`, `"reason": ""`)
}

func TestExplain(t *testing.T) {
	tests := []struct {
		args []string
		code int
		want string
	}{
		{nil, exitOK, "topic-partitions-changed"},
		{[]string{"field-removed"}, exitOK, diff.RuleFieldRemoved.Explain().Safely},
		{[]string{"nope"}, exitError, `unknown rule "nope"`},
	}
	for _, tt := range tests {
		var out bytes.Buffer
		if code := run(append([]string{"explain"}, tt.args...), &out, &out); code != tt.code {
			t.Errorf("explain %q: exit code = %d, want %d", tt.args, code, tt.code)
		}
		contains(t, out.String(), tt.want)
	}
}

func TestTimeoutHint(t *testing.T) {
	if got := hintFor(context.DeadlineExceeded); !strings.Contains(got, "--timeout") {
		t.Errorf("hint = %q", got)
	}
	if got := hintFor(errors.New("something else")); got != "" {
		t.Errorf("hint for an unknown error = %q, want none", got)
	}
}
