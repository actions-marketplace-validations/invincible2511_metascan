package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/invincible2511/metascan"
)

// gitBase reads files as they were in another commit.
type gitBase struct {
	dir, ref, commit string
}

// openBase finds the commit to compare with. A tag or commit is used as it is.
// For a branch it is the commit where HEAD left the branch, because comparing
// with its tip would report newer work on that branch as removed here. The
// note is set when only the tip is known, as in a shallow clone.
func openBase(ctx context.Context, dir, ref string) (b gitBase, note string, err error) {
	if strings.HasPrefix(ref, "-") {
		return b, "", fmt.Errorf("--base: %q is not a branch, tag or commit", ref)
	}
	b = gitBase{dir: dir, ref: ref}
	if _, err := b.git(ctx, "rev-parse", "--git-dir"); err != nil {
		return b, "", fmt.Errorf("--base: %w", err)
	}
	if b.has(ctx, "refs/heads/"+ref) && b.has(ctx, "refs/tags/"+ref) {
		return b, "", fmt.Errorf("--base: %q is both a branch and a tag; write refs/heads/%s or refs/tags/%s", ref, ref, ref)
	}
	tip, err := b.git(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		branch := strings.TrimPrefix(ref, "origin/")
		return b, "", withHint(fmt.Errorf("--base: git has no %q here", ref),
			"A CI checkout often holds one commit only. Fetch the branch first:\n"+
				"  git fetch --no-tags --depth=1 origin +refs/heads/"+branch+":refs/remotes/origin/"+branch)
	}
	b.commit = strings.TrimSpace(string(tip))
	full, err := b.git(ctx, "rev-parse", "--symbolic-full-name", ref)
	if err != nil {
		return b, "", fmt.Errorf("--base: %w", err)
	}
	if name := string(full); !strings.HasPrefix(name, "refs/heads/") && !strings.HasPrefix(name, "refs/remotes/") {
		return b, "", nil
	}
	fork, err := b.git(ctx, "merge-base", b.commit, "HEAD")
	var exit *exec.ExitError
	switch {
	case err == nil:
		b.commit = strings.TrimSpace(string(fork))
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		note = fmt.Sprintf("git does not know where this branch left %s, so its latest commit is used. Newer work there can look removed here", ref)
	default:
		return b, "", fmt.Errorf("--base: %w", err)
	}
	return b, note, nil
}

func (b gitBase) has(ctx context.Context, ref string) bool {
	_, err := b.git(ctx, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

// repairHint is for a file in the base commit that cannot be used, because it
// would also stop the change that repairs it.
const repairHint = "If this change repairs or replaces it, check once without --base (base: none in the GitHub Action)."

// read returns the content of the file at path in the base commit. It returns
// false if the commit has no such file.
func (b gitBase) read(ctx context.Context, path string) ([]byte, bool, error) {
	dir, err := filepath.Abs(b.dir)
	if err != nil {
		return nil, false, err
	}
	if path, err = filepath.Abs(path); err != nil {
		return nil, false, err
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return nil, false, err
	}
	rel = filepath.ToSlash(rel)
	found, err := b.git(ctx, "ls-tree", "--name-only", b.commit, "--", rel)
	if err != nil || len(found) == 0 {
		return nil, false, err
	}
	data, err := b.git(ctx, "cat-file", "blob", b.commit+":./"+rel)
	return data, err == nil, err
}

// config returns the configuration of the base commit, if it has one.
func (b gitBase) config(ctx context.Context, path string) (*config, error) {
	data, ok, err := b.read(ctx, path)
	if err != nil || !ok {
		return nil, err
	}
	c, err := parseConfig(bytes.NewReader(data), path+" on "+b.ref)
	if err != nil {
		return nil, withHint(err, repairHint)
	}
	c.dir = filepath.Dir(path)
	return &c, nil
}

func (b gitBase) snapshot(ctx context.Context, path string) (metascan.Catalog, bool, error) {
	data, ok, err := b.read(ctx, path)
	if err != nil || !ok {
		return metascan.Catalog{}, false, err
	}
	cat, err := metascan.Decode(bytes.NewReader(data))
	if err != nil {
		return metascan.Catalog{}, false, withHint(fmt.Errorf("%s on %s: %w", filepath.ToSlash(path), b.ref, err), repairHint)
	}
	return cat, true, nil
}

func (b gitBase) git(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", b.dir}, args...)...)
	// Git sets these for hooks, and they would win over -C.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_PREFIX"}, name)
	})
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}
