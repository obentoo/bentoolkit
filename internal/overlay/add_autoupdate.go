package overlay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/config"
	"github.com/obentoo/bentoolkit/internal/common/git"
	"github.com/obentoo/bentoolkit/internal/common/written"
)

// Refusal reasons for a recorded path `overlay add --autoupdate` will not
// stage. They are printed as they are, so they stay stable words.
const (
	// ReasonDirtyBeforeApply: the path already held uncommitted changes the
	// record could not account for, so another session's edit may be inside
	// it, even when its hash still matches.
	ReasonDirtyBeforeApply = "dirty-before-apply"
	// ReasonChangedSinceApply: the path's content or existence is no longer
	// what the Apply left.
	ReasonChangedSinceApply = "changed-since-apply"
)

// ErrNoAutoupdateRecord is returned when there is nothing recorded to stage.
var ErrNoAutoupdateRecord = errors.New("no autoupdate record: nothing staged")

// ErrForeignStaged is returned when the index already holds paths the record
// does not list: the next commit would carry them, so nothing is staged.
var ErrForeignStaged = errors.New("the index already holds paths the autoupdate did not write: nothing staged")

// ErrRefusedPaths is returned when some recorded paths were refused; the
// others were staged.
var ErrRefusedPaths = errors.New("some recorded paths were not staged")

// Refusal is a recorded path left unstaged, with why.
type Refusal struct {
	Path   string
	Reason string
}

// AutoupdateAddResult is what `overlay add --autoupdate` did.
type AutoupdateAddResult struct {
	// Staged are the recorded paths now in the index, deletions included.
	Staged []string
	// Refused are recorded paths left unstaged and kept in the record.
	Refused []Refusal
	// Foreign are dirty paths of the checkout the record does not list; they
	// are left as they are.
	Foreign []string
	// ForeignStaged are paths already in the index that the record does not
	// list. When any exists nothing is staged.
	ForeignStaged []string
}

// AddAutoupdate stages exactly the paths the autoupdate record lists and still
// holds at the content the Apply left, removes them from the record, and
// names every other dirty path as left unstaged. A bare `overlay add` stages
// the whole checkout and so can publish another session's work under an
// autoupdate message.
//
// The result comes back with the error whenever anything was decided, so a
// partial failure still reports what was staged.
func AddAutoupdate(ctx context.Context, cfg *config.Config) (*AutoupdateAddResult, error) {
	overlayPath, err := cfg.GetOverlayPath()
	if err != nil {
		return nil, err
	}
	runner := git.NewGitRunner(overlayPath)
	dir, err := written.Dir(ctx, runner)
	if err != nil {
		return nil, err
	}
	rec, err := written.Load(dir)
	if err != nil {
		return nil, err
	}
	if len(rec.Entries) == 0 {
		return nil, ErrNoAutoupdateRecord
	}
	recorded := make(map[string]bool, len(rec.Entries))
	for _, e := range rec.Entries {
		recorded[e.Path] = true
	}

	res := &AutoupdateAddResult{}
	if res.ForeignStaged, err = foreignInIndex(ctx, runner, recorded); err != nil {
		return nil, err
	}
	if len(res.ForeignStaged) > 0 {
		return res, fmt.Errorf("%w: %s", ErrForeignStaged, strings.Join(res.ForeignStaged, ", "))
	}

	root, err := runner.Run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("locating the checkout root of %s: %w", overlayPath, err)
	}
	stageErr := stageRecorded(ctx, runner, strings.TrimRight(string(root), "\n"), rec.Entries, res, dir)

	foreign, ferr := foreignDirty(ctx, runner, recorded)
	res.Foreign = foreign
	switch {
	case stageErr != nil:
		return res, errors.Join(stageErr, ferr)
	case ferr != nil:
		return res, ferr
	case len(res.Refused) > 0:
		return res, ErrRefusedPaths
	}
	return res, nil
}

// stageRecorded stages each recorded path that still matches the record,
// stopping at the first git failure, then removes what it staged from the
// record. A recorded deletion of a path git never knew is consumed with
// nothing to stage.
func stageRecorded(ctx context.Context, runner *git.GitRunner, root string, entries []written.Entry, res *AutoupdateAddResult, dir string) error {
	consumed := map[string]string{}
	var gitErr error
	for _, e := range entries {
		if e.DirtyBefore {
			res.Refused = append(res.Refused, Refusal{Path: e.Path, Reason: ReasonDirtyBeforeApply})
			continue
		}
		sha, deleted, err := written.CurrentState(root, e.Path)
		if err != nil || sha != e.SHA256 || deleted != e.Deleted {
			res.Refused = append(res.Refused, Refusal{Path: e.Path, Reason: ReasonChangedSinceApply})
			continue
		}
		if gitErr != nil {
			continue
		}
		staged, err := stageOne(ctx, runner, e)
		if err != nil {
			gitErr = fmt.Errorf("staging %s: %w", e.Path, err)
			continue
		}
		consumed[e.Path] = e.SHA256
		if staged {
			res.Staged = append(res.Staged, e.Path)
		}
	}
	if len(consumed) == 0 {
		return gitErr
	}
	if err := written.Remove(dir, consumed); err != nil {
		return errors.Join(gitErr, fmt.Errorf("the record still lists the staged paths: %w", err))
	}
	return gitErr
}

// stageOne stages one recorded path. Pathspecs are literal, so a file name
// holding a glob character is never read as a pattern. It reports false when
// there was nothing to stage: a recorded deletion of a path neither the index
// nor HEAD holds (an Apply created it and a later one removed it).
func stageOne(ctx context.Context, runner *git.GitRunner, e written.Entry) (bool, error) {
	if e.Deleted {
		inIndex, err := runner.Run(ctx, "--literal-pathspecs", "ls-files", "-z", "--cached", "--", e.Path)
		if err != nil {
			return false, err
		}
		if len(inIndex) == 0 {
			_, headErr := runner.Run(ctx, "cat-file", "-e", "HEAD:"+e.Path)
			// In HEAD and not in the index: the removal is already staged.
			return headErr == nil, nil
		}
	}
	if _, err := runner.Run(ctx, "--literal-pathspecs", "add", "-A", "--", e.Path); err != nil {
		return false, err
	}
	return true, nil
}

// foreignInIndex lists the paths the index holds against HEAD that the record
// does not list.
func foreignInIndex(ctx context.Context, runner *git.GitRunner, recorded map[string]bool) ([]string, error) {
	out, err := runner.Run(ctx, "diff", "--cached", "--name-only", "--no-renames", "-z")
	if err != nil {
		return nil, fmt.Errorf("listing the paths already staged: %w", err)
	}
	var foreign []string
	for _, p := range bytes.Split(out, []byte{0}) {
		if len(p) > 0 && !recorded[string(p)] {
			foreign = append(foreign, string(p))
		}
	}
	slices.Sort(foreign)
	return foreign, nil
}

// foreignDirty lists the dirty paths of the checkout the record does not
// list. A refused recorded path is named among the refusals, not here.
func foreignDirty(ctx context.Context, runner *git.GitRunner, recorded map[string]bool) ([]string, error) {
	paths, err := written.DirtyPaths(ctx, runner)
	if err != nil {
		return nil, err
	}
	var foreign []string
	for _, p := range paths {
		if !recorded[p] && !slices.Contains(foreign, p) {
			foreign = append(foreign, p)
		}
	}
	slices.Sort(foreign)
	return foreign, nil
}
