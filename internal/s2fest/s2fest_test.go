package s2fest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openpak/news/internal/byml"
	"github.com/openpak/news/internal/datasetfiles"
)

func sampleTemplate(t *testing.T) []byte {
	t.Helper()
	line := func(speaker, text string) []any {
		return []any{byml.Hash{
			"CameraType": "Invalid",
			"Command":    "Speak",
			"Emotion":    "Happy",
			"Speaker":    speaker,
			"Text":       text,
			"WaitButton": "True",
		}}
	}
	doc := byml.Hash{
		"Version":      int32(26),
		"FestivalId":   int32(4064),
		"SpecialStage": int32(9999),
		"Rule":         "cPnt",
		"Time": byml.Hash{
			"Announce": "2020-01-01T00:00:00+00:00",
			"Start":    "2020-01-02T00:00:00+00:00",
			"End":      "2020-01-03T00:00:00+00:00",
			"Result":   "2020-01-03T01:00:00+00:00",
		},
		"Teams": []any{
			byml.Hash{
				"Color":     []any{float32(0.9), float32(0.25), float32(0.2), float32(1)},
				"Name":      byml.Hash{"USen": "OLD_A", "EUen": "OLD_A", "JPja": "OLD_A"},
				"ShortName": byml.Hash{"USen": "OLD_A", "EUen": "OLD_A", "JPja": "OLD_A"},
			},
			byml.Hash{
				"Color":     []any{float32(0.2), float32(0.55), float32(0.9), float32(1)},
				"Name":      byml.Hash{"USen": "OLD_B", "EUen": "OLD_B", "JPja": "OLD_B"},
				"ShortName": byml.Hash{"USen": "OLD_B", "EUen": "OLD_B", "JPja": "OLD_B"},
			},
			byml.Hash{
				"Color": []any{float32(0.3), float32(0.8), float32(0.35), float32(1)},
			},
		},
		"News": []any{
			byml.Hash{"NewsType": "Announce", "USen": line("Left", "old announce"), "JPja": line("Left", "old jp")},
			byml.Hash{"NewsType": "Start", "USen": line("Left", "old start")},
			byml.Hash{"NewsType": "ResultA", "USen": line("Right", "old a")},
			byml.Hash{"NewsType": "ResultB", "USen": line("Left", "old b")},
		},
	}
	b, err := byml.Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func setupDataset(t *testing.T) (string, []byte) {
	t.Helper()
	root := t.TempDir()
	tpl := sampleTemplate(t)
	fesDir := filepath.Join(root, TitleID, "files", "fesdata")
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	festPath := filepath.Join(fesDir, "Festival.byaml")
	if err := os.WriteFile(festPath, tpl, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(tpl)
	mf := map[string]any{
		"format":      1,
		"title_id":    TitleID,
		"valid_from":  time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		"valid_until": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339),
		"files": []map[string]any{
			{
				"path":   FestivalPath,
				"size":   len(tpl),
				"sha256": hex.EncodeToString(sum[:]),
				"url":    "/api/emulator/v1/bcat/titles/" + TitleID + "/files/" + FestivalPath,
			},
		},
	}
	mb, _ := json.MarshalIndent(mf, "", "  ")
	if err := os.WriteFile(filepath.Join(root, TitleID, "manifest.json"), mb, 0o644); err != nil {
		t.Fatal(err)
	}
	return root, tpl
}

func TestDryRunPublishAndReload(t *testing.T) {
	root, origTpl := setupDataset(t)
	src, err := datasetfiles.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(root, src.Reload)

	base := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	stage := 5
	plan := Plan{
		ID:           4101,
		Teams:        []string{"Snow", "Sun"},
		SpecialStage: &stage,
		Colors:       [][4]float32{{0.1, 0.7, 0.95, 1}, {1, 0.6, 0.1, 1}},
		Announce:     base,
		Start:        base.Add(24 * time.Hour),
		End:          base.Add(48 * time.Hour),
		Result:       base.Add(49 * time.Hour),
	}

	dry, err := runner.DryRun(plan)
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if !dry.OK || dry.Festival.ID != 4101 || dry.Festival.SpecialStage != 5 {
		t.Fatalf("unexpected dry-run result: %+v", dry)
	}
	// Disk must remain untouched after dry-run.
	onDisk, _ := os.ReadFile(filepath.Join(root, TitleID, "files", "fesdata", "Festival.byaml"))
	if string(onDisk) != string(origTpl) {
		t.Fatal("dry-run modified Festival.byaml on disk")
	}

	pub, err := runner.Publish(plan)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if pub.SHA256 != dry.SHA256 || pub.Bytes != dry.Bytes {
		t.Fatalf("publish mismatch dry-run: pub=%+v dry=%+v", pub, dry)
	}
	cur, err := runner.Current()
	if err != nil {
		t.Fatal(err)
	}
	if cur.ID != 4101 || len(cur.Teams) != 2 || cur.Teams[0].Name != "Snow" || cur.Teams[1].Name != "Sun" {
		t.Fatalf("current after publish: %+v", cur)
	}

	// Verify WaitButton type stayed string ("True") and third team entry remained untouched.
	afterRaw, _ := os.ReadFile(filepath.Join(root, TitleID, "files", "fesdata", "Festival.byaml"))
	decoded, err := byml.Decode(afterRaw)
	if err != nil {
		t.Fatal(err)
	}
	hash := decoded.(byml.Hash)
	if teams := hash["Teams"].([]any); len(teams) != 3 {
		t.Fatalf("expected 3 teams, got %d", len(teams))
	}
	news := hash["News"].([]any)
	ann := news[0].(byml.Hash)
	if txt := ann["USen"].([]any)[0].(byml.Hash)["Text"]; txt != "Snow vs Sun!" {
		t.Fatalf("announce text=%v", txt)
	}
	if wb := ann["USen"].([]any)[0].(byml.Hash)["WaitButton"]; wb != "True" {
		t.Fatalf("WaitButton type altered: %T %v", wb, wb)
	}

	// Reloaded datasetfiles snapshot serves the updated SHA-256 and extends valid_until.
	ds, _, err := src.CurrentDataset(t.Context(), TitleID)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Files[0].SHA256 != pub.SHA256 || ds.ValidUntil == nil || ds.ValidUntil.Before(plan.Result.Add(23*time.Hour)) {
		t.Fatalf("reloaded dataset mismatch: %+v", ds)
	}
}
