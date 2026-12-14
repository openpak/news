// SPDX-License-Identifier: AGPL-3.0-only
package t99cup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openpak/news/internal/datasetfiles"
)

func TestEncodeParseAndPreservation(t *testing.T) {
	root := t.TempDir()
	src, err := datasetfiles.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(root, src.Reload)

	// Place pre-existing asset and theme files that must survive cup publish and delete.
	assetDir := filepath.Join(root, TitleID, "files", "event_asset_02")
	themeDir := filepath.Join(root, TitleID, "files", "theme_data_03")
	if err := os.MkdirAll(assetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(themeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetDir, "event.dat"), []byte("asset-dat"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(themeDir, "master00.dat"), []byte("theme-master"), 0o644); err != nil {
		t.Fatal(err)
	}

	base := time.Now().UTC().Truncate(time.Second)
	rom := 0
	matchID := 3
	skip := true
	preview := base.Add(-10 * time.Minute)
	erase := base.Add(72 * time.Hour)
	plan := Plan{
		ID:          42,
		Rom:         &rom,
		Mode:        1,
		PreviewDate: &preview,
		BeginDate:   base.Add(-5 * time.Minute),
		EndDate:     base.Add(48 * time.Hour),
		EraseDate:   &erase,
		Condition:   "100",
		Reward:      "theme42",
		Locale:      "en",
		DefLang:     "en",
		MatchID:     &matchID,
		MovieSkip:   &skip,
	}

	dry, err := runner.Publish(plan, true)
	if err != nil || !dry.DryRun || dry.EventCode != "ev0042" {
		t.Fatalf("dry publish: %+v err=%v", dry, err)
	}
	st0, err := runner.Status()
	if err != nil || st0.HasEventDat || len(st0.PreservedFiles) != 2 {
		t.Fatalf("dry-run mutated disk or missed preserved files: %+v err=%v", st0, err)
	}

	pub, err := runner.Publish(plan, false)
	if err != nil || pub.DryRun || pub.EventCode != "ev0042" || len(pub.PreservedFiles) != 2 {
		t.Fatalf("live publish: %+v err=%v", pub, err)
	}

	ds, _, err := src.CurrentDataset(t.Context(), TitleID)
	if err != nil || len(ds.Files) != 3 {
		t.Fatalf("dataset after publish: %+v err=%v", ds, err)
	}
	raw, err := os.ReadFile(filepath.Join(root, TitleID, "files", EventInfoPath))
	if err != nil || !bytes.HasPrefix(raw, []byte("{Id:42\x00")) || !bytes.Contains(raw, []byte("BeginDate:")) {
		t.Fatalf("unexpected event.dat bytes: %q err=%v", raw, err)
	}

	st1, err := runner.Status()
	if err != nil || !st1.HasEventDat || st1.Phase != "live" || st1.Cup == nil || *st1.Cup.MatchID != 3 || st1.Cup.AreaCode != "_def" {
		t.Fatalf("status after publish: %+v err=%v", st1, err)
	}

	// Delete removes event.dat while preserving theme/asset files cleanly.
	del, err := runner.Delete()
	if err != nil || !del.Deleted || len(del.PreservedFiles) != 2 {
		t.Fatalf("delete with preserved files: %+v err=%v", del, err)
	}
	if _, err := os.Stat(filepath.Join(root, TitleID, "files", EventInfoPath)); !os.IsNotExist(err) {
		t.Fatalf("event.dat survived delete")
	}
	dsAfter, _, err := src.CurrentDataset(t.Context(), TitleID)
	if err != nil || len(dsAfter.Files) != 2 {
		t.Fatalf("dataset files after delete: %+v err=%v", dsAfter, err)
	}
}

func TestRejectsBadCupAndDeletesTitleWhenEmpty(t *testing.T) {
	root := t.TempDir()
	runner := NewRunner(root, nil)
	now := time.Now().UTC().Truncate(time.Second)

	badCases := []Plan{
		{ID: 0, BeginDate: now, EndDate: now.Add(time.Hour)},
		{ID: 1, BeginDate: now, EndDate: now},
		{ID: 1, BeginDate: now, EndDate: now.Add(time.Hour), Condition: "a:b"},
		{ID: 1, BeginDate: now, EndDate: now.Add(time.Hour), DefLang: "too-long-lang"},
	}
	for i, c := range badCases {
		if _, _, err := Encode(c); !errors.Is(err, ErrInvalidCup) {
			t.Fatalf("case %d: expected ErrInvalidCup, got %v", i, err)
		}
	}

	if _, err := runner.Publish(Plan{ID: 7, BeginDate: now.Add(-time.Minute), EndDate: now.Add(time.Hour)}, false); err != nil {
		t.Fatal(err)
	}
	del, err := runner.Delete()
	if err != nil || !del.Deleted {
		t.Fatalf("delete empty title: %+v err=%v", del, err)
	}
	if _, err := os.Stat(filepath.Join(root, TitleID)); !os.IsNotExist(err) {
		t.Fatalf("expected title dir deleted when no assets remain")
	}
}
