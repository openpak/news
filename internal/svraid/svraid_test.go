// SPDX-License-Identifier: AGPL-3.0-only
package svraid

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/openpak/news/internal/datasetfiles"
)

// syntheticFlatBuffer creates a minimal structurally valid FlatBuffer in memory
// strictly for unit tests (rootOff=8, empty vtable at offset 4, 4-byte table at offset 8).
func syntheticFlatBuffer() []byte {
	b := make([]byte, 12)
	binary.LittleEndian.PutUint32(b[0:4], 8) // root offset -> byte 8
	binary.LittleEndian.PutUint16(b[4:6], 4) // vtable size = 4
	binary.LittleEndian.PutUint16(b[6:8], 4) // table size = 4
	binary.LittleEndian.PutUint32(b[8:12], 4) // vtable_rel = +4 (8 - 4 = 4)
	return b
}

func syntheticPackFiles() map[string]string {
	idBytes := make([]byte, 4)
	binary.LittleEndian.PutUint32(idBytes, 20261214)
	fb := base64.StdEncoding.EncodeToString(syntheticFlatBuffer())
	return map[string]string{
		"event_raid_identifier":     base64.StdEncoding.EncodeToString(idBytes),
		"raid_enemy_array":          fb,
		"fixed_reward_item_array":   fb,
		"lottery_reward_item_array": fb,
		"raid_priority_array":       fb,
	}
}

func TestInlinePublishDryRunAndDelete(t *testing.T) {
	root := t.TempDir()
	src, err := datasetfiles.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(root, "", src.Reload)

	req := PublishRequest{
		Target:  "both",
		EventID: "SV-TEST-01",
		Files:   syntheticPackFiles(),
	}
	dry, err := runner.Publish(req, true)
	if err != nil || !dry.DryRun || len(dry.Targets) != 2 || dry.Targets[0].Identifier != 20261214 {
		t.Fatalf("dry-run: %+v err=%v", dry, err)
	}
	st0, err := runner.Status()
	if err != nil || st0.Targets[0].Active || st0.Targets[1].Active {
		t.Fatalf("dry-run modified disk: %+v err=%v", st0, err)
	}

	pub, err := runner.Publish(req, false)
	if err != nil || pub.DryRun || len(pub.Targets) != 2 {
		t.Fatalf("live publish: %+v err=%v", pub, err)
	}
	for _, tid := range []string{ScarletTitleID, VioletTitleID} {
		ds, _, err := src.CurrentDataset(t.Context(), tid)
		if err != nil || len(ds.Files) != 5 {
			t.Fatalf("%s dataset: %+v err=%v", tid, ds, err)
		}
	}

	del, err := runner.Delete("scarlet")
	if err != nil || !del.Deleted["scarlet"] || del.Deleted["violet"] {
		t.Fatalf("delete scarlet: %+v err=%v", del, err)
	}
	if _, _, err := src.CurrentDataset(t.Context(), ScarletTitleID); err == nil {
		t.Fatal("scarlet still active after delete")
	}
	if _, _, err := src.CurrentDataset(t.Context(), VioletTitleID); err != nil {
		t.Fatalf("violet affected by scarlet delete: %v", err)
	}
}

func TestPackDirAndValidationRejects(t *testing.T) {
	root := t.TempDir()
	packsDir := t.TempDir()
	pack := filepath.Join(packsDir, "rayquaza")
	if err := os.MkdirAll(pack, 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range syntheticPackFiles() {
		raw, _ := base64.StdEncoding.DecodeString(v)
		if err := os.WriteFile(filepath.Join(pack, k), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	runner := NewRunner(root, packsDir, nil)
	if res, err := runner.Publish(PublishRequest{Target: "scarlet", PackID: "rayquaza"}, false); err != nil || len(res.Targets) != 1 {
		t.Fatalf("pack publish: %+v err=%v", res, err)
	}

	// Reject missing required file, bad FlatBuffer, and path traversal pack IDs.
	badFiles := syntheticPackFiles()
	delete(badFiles, "raid_priority_array")
	if _, err := runner.Publish(PublishRequest{Files: badFiles}, true); !errors.Is(err, ErrInvalidRaid) {
		t.Fatalf("expected ErrInvalidRaid for missing file, got %v", err)
	}

	badFB := syntheticPackFiles()
	badFB["raid_enemy_array"] = base64.StdEncoding.EncodeToString([]byte("not-flatbuffer"))
	if _, err := runner.Publish(PublishRequest{Files: badFB}, true); !errors.Is(err, ErrInvalidRaid) {
		t.Fatalf("expected ErrInvalidRaid for corrupt FlatBuffer, got %v", err)
	}

	if _, err := runner.Publish(PublishRequest{PackID: "../escape"}, true); !errors.Is(err, ErrInvalidRaid) {
		t.Fatalf("expected ErrInvalidRaid for traversal pack_id, got %v", err)
	}
}
