// SPDX-License-Identifier: AGPL-3.0-only
package bcatwrite

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openpak/news/internal/bcatcontainer"
	"github.com/openpak/news/internal/datasetfiles"
)

func TestWriteReadAndRemoveTitleDataset(t *testing.T) {
	root := t.TempDir()
	titleID := "010040600c5ce000"
	now := time.Now().UTC()

	files := map[string][]byte{
		"event_info_02/event.dat": []byte("{Id:1\x00}"),
		"event_asset_02/icon.dat": []byte("asset-bytes"),
	}
	entries, err := WriteTitleDataset(root, titleID, now.Add(-time.Minute), now.Add(time.Hour), files, map[string]string{"note": "test"})
	if err != nil {
		t.Fatalf("WriteTitleDataset: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries: %d", len(entries))
	}

	// datasetfiles.Load must accept the written dataset cleanly.
	src, err := datasetfiles.Load(root)
	if err != nil {
		t.Fatalf("datasetfiles.Load: %v", err)
	}
	if _, _, err := src.CurrentDataset(t.Context(), titleID); err != nil {
		t.Fatalf("CurrentDataset: %v", err)
	}

	preserved, err := ReadDirFiles(root, titleID, "event_asset_02")
	if err != nil || string(preserved["event_asset_02/icon.dat"]) != "asset-bytes" {
		t.Fatalf("ReadDirFiles: %+v err=%v", preserved, err)
	}

	// Removing event.dat while rewriting with only preserved asset cleans old files cleanly.
	if _, err := WriteTitleDataset(root, titleID, now.Add(-time.Minute), now.Add(time.Hour), preserved, nil); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if _, err := ReadFile(root, titleID, "event_info_02/event.dat"); !os.IsNotExist(err) {
		t.Fatalf("expected stale event.dat removed, got err=%v", err)
	}
	if err := src.Reload(); err != nil {
		t.Fatalf("Reload after prune: %v", err)
	}

	removed, err := RemoveTitleDataset(root, titleID)
	if err != nil || !removed {
		t.Fatalf("RemoveTitleDataset: removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(root, titleID)); !os.IsNotExist(err) {
		t.Fatalf("expected title dir removed")
	}
}

func TestWriteTitleDatasetRejectsBadInputsWithoutPollutingRoot(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()

	if _, err := WriteTitleDataset(root, "010040600c5ce000", now, now.Add(time.Hour), map[string][]byte{
		"bad/path/too/deep": []byte("x"),
	}, nil); err == nil {
		t.Fatal("expected deep path error")
	}
	if _, err := WriteTitleDataset(root, "010040600c5ce000", now, now.Add(time.Hour), map[string][]byte{
		"dir/big.bin": make([]byte, bcatcontainer.MaxPayload+1),
	}, nil); err == nil {
		t.Fatal("expected oversize error")
	}
	if _, err := datasetfiles.Load(root); err != nil {
		t.Fatalf("root polluted on error: %v", err)
	}
}
