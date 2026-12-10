package validate

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// published_with survives a write and a read, and a record that assumed
// nothing does not carry the key at all, so records written before the field
// existed and after it are the same bytes.
func TestStageRecordPublishedWithRoundTrips(t *testing.T) {
	root := t.TempDir()
	rec := StageRecord{Package: "media-libs/mesa", Version: "27.0.0_pre20261126", Depth: DepthPatches, Gates: []GateResult{}}

	if err := WriteStageRecord(root, rec); err != nil {
		t.Fatalf("WriteStageRecord: %v", err)
	}
	body, err := os.ReadFile(StageRecordPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "published_with") {
		t.Errorf("a record that assumed nothing carries the key:\n%s", body)
	}

	rec.PublishedWith = []string{"dev-util/mesa_clc-27.0.0_pre20261126"}
	if err := WriteStageRecord(root, rec); err != nil {
		t.Fatalf("WriteStageRecord: %v", err)
	}
	got, err := ReadStageRecord(root)
	if err != nil {
		t.Fatalf("ReadStageRecord: %v", err)
	}
	if !slices.Equal(got.PublishedWith, rec.PublishedWith) {
		t.Errorf("PublishedWith = %v, want %v", got.PublishedWith, rec.PublishedWith)
	}
}

func TestSiblingOfRun(t *testing.T) {
	if cpv, ok := SiblingOfRun("dev-util/mesa_clc-27.0.0 (a candidate of this run)"); !ok || cpv != "dev-util/mesa_clc-27.0.0" {
		t.Errorf("SiblingOfRun = %q, %v; want the bare cpv", cpv, ok)
	}
	for _, entry := range []string{"dev-util/mesa_clc-27.0.0", "dev-libs/x-1 (held by the cooldown)", "sys-libs/old-1 (blocks the candidate)"} {
		if _, ok := SiblingOfRun(entry); ok {
			t.Errorf("%q was read as a candidate of this run", entry)
		}
	}
}
