package overlay

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/provider"
	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// fetchedProvider is a provider that fetches its whole repository first, as a
// git clone does. prepare is what the fetch does.
type fetchedProvider struct {
	prepare            func(ctx context.Context) error
	prepared, lookups  atomic.Int32
	lookedUpUnprepared atomic.Bool
}

func (p *fetchedProvider) Prepare(ctx context.Context) error {
	p.prepared.Add(1)
	return p.prepare(ctx)
}

func (p *fetchedProvider) GetPackageVersions(context.Context, string, string) ([]string, error) {
	p.lookups.Add(1)
	if p.prepared.Load() == 0 {
		p.lookedUpUnprepared.Store(true)
	}
	return []string{"1.0"}, nil
}

func (p *fetchedProvider) GetName() string   { return "fetched" }
func (p *fetchedProvider) SupportsAPI() bool { return false }
func (p *fetchedProvider) Close() error      { return nil }

var comparedPackages = []repo.PackageInfo{
	{Category: "app-misc", Package: "bar", LatestVersion: "1.0"},
	{Category: "app-misc", Package: "foo", LatestVersion: "1.0"},
}

func TestCompareFetchesTheRepositoryOnceBeforeAnyLookup(t *testing.T) {
	prov := &fetchedProvider{prepare: func(context.Context) error { return nil }}

	report, err := CompareWithProvider(t.Context(), comparedPackages, prov, CompareOptions{})
	if err != nil {
		t.Fatalf("CompareWithProvider: %v", err)
	}
	if report.UpToDateCount != 2 {
		t.Errorf("UpToDateCount = %d, want 2", report.UpToDateCount)
	}
	if n := prov.prepared.Load(); n != 1 || prov.lookedUpUnprepared.Load() {
		t.Errorf("Prepare ran %d times (a lookup came first: %t), want once and before every lookup", n, prov.lookedUpUnprepared.Load())
	}
}

// A repository that cannot be fetched is one error. It used to be one row per
// package, each with the same cause, in a report that compared nothing and an
// exit code of 0.
func TestCompareStopsWhenTheRepositoryCannotBeFetched(t *testing.T) {
	cause := errors.New("repository not found")
	prov := &fetchedProvider{prepare: func(context.Context) error { return cause }}

	report, err := CompareWithProvider(t.Context(), comparedPackages, prov, CompareOptions{})
	if !errors.Is(err, cause) {
		t.Fatalf("CompareWithProvider error = %v, want one wrapping %v", err, cause)
	}
	if n := prov.lookups.Load(); n != 0 {
		t.Errorf("%d lookups ran after the fetch failed, want 0", n)
	}
	if report == nil || len(report.Results) != 0 || report.Interrupted {
		t.Errorf("report = %+v, want an empty one that was not interrupted", report)
	}
}

func TestCompareCancelledWhileFetchingIsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	prov := &fetchedProvider{prepare: func(ctx context.Context) error {
		cancel()
		return ctx.Err()
	}}

	report, err := CompareWithProvider(ctx, comparedPackages, prov, CompareOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("CompareWithProvider error = %v, want one wrapping context.Canceled", err)
	}
	if report == nil || !report.Interrupted {
		t.Errorf("report = %+v, want one marked Interrupted", report)
	}
}

func TestCompareOfNothingFetchesNothing(t *testing.T) {
	prov := &fetchedProvider{prepare: func(context.Context) error { return errors.New("unreachable") }}
	if _, err := CompareWithProvider(t.Context(), nil, prov, CompareOptions{}); err != nil {
		t.Errorf("CompareWithProvider without packages: %v", err)
	}
	if n := prov.prepared.Load(); n != 0 {
		t.Errorf("Prepare ran %d times without a package to compare, want 0", n)
	}
}

var _ provider.Preparer = (*fetchedProvider)(nil)
