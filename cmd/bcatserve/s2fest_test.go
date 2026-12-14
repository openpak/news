// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openpak/news/internal/byml"
	"github.com/openpak/news/internal/datasetfiles"
	"github.com/openpak/news/internal/s2fest"
	"github.com/openpak/news/render/switchbcat"
)

func setupS2FestServer(t *testing.T) (string, *http.ServeMux, http.Handler) {
	t.Helper()
	root := t.TempDir()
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
	tpl, err := byml.Encode(byml.Hash{
		"Version":      int32(26),
		"FestivalId":   int32(4064),
		"SpecialStage": int32(9999),
		"Time": byml.Hash{
			"Announce": "2020-01-01T00:00:00+00:00",
			"Start":    "2020-01-02T00:00:00+00:00",
			"End":      "2020-01-03T00:00:00+00:00",
			"Result":   "2020-01-03T01:00:00+00:00",
		},
		"Teams": []any{
			byml.Hash{"Color": []any{float32(0.9), float32(0.2), float32(0.2), float32(1)}, "Name": byml.Hash{"USen": "A"}, "ShortName": byml.Hash{"USen": "A"}},
			byml.Hash{"Color": []any{float32(0.2), float32(0.4), float32(0.9), float32(1)}, "Name": byml.Hash{"USen": "B"}, "ShortName": byml.Hash{"USen": "B"}},
		},
		"News": []any{
			byml.Hash{"NewsType": "Announce", "USen": line("Left", "a")},
			byml.Hash{"NewsType": "Start", "USen": line("Left", "s")},
			byml.Hash{"NewsType": "ResultA", "USen": line("Right", "ra")},
			byml.Hash{"NewsType": "ResultB", "USen": line("Left", "rb")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fesDir := filepath.Join(root, s2fest.TitleID, "files", "fesdata")
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "Festival.byaml"), tpl, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(tpl)
	mf, _ := json.Marshal(map[string]any{
		"format":      1,
		"title_id":    s2fest.TitleID,
		"valid_from":  time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		"valid_until": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339),
		"files": []map[string]any{{
			"path":   s2fest.FestivalPath,
			"size":   len(tpl),
			"sha256": hex.EncodeToString(sum[:]),
			"url":    "/api/emulator/v1/bcat/titles/" + s2fest.TitleID + "/files/" + s2fest.FestivalPath,
		}},
	})
	if err := os.WriteFile(filepath.Join(root, s2fest.TitleID, "manifest.json"), mf, 0o644); err != nil {
		t.Fatal(err)
	}
	src, err := datasetfiles.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerInternal(mux, src)
	registerS2Fest(mux, root, src.Reload)
	mux.Handle("/", switchbcat.NewService(src, "", nil).Mux())
	return root, mux, mux
}

func TestS2FestHTTPEndpoints(t *testing.T) {
	_, mux, _ := setupS2FestServer(t)

	do := func(method, path, key string, body []byte) *httptest.ResponseRecorder {
		var r *bytes.Reader
		if body != nil {
			r = bytes.NewReader(body)
		} else {
			r = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, r)
		if key != "" {
			req.Header.Set("X-Internal-Key", key)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	t.Setenv("BCAT_S2_FEST_ADMIN_KEY", "")
	if c := do(http.MethodGet, "/internal/v1/s2/festival/current", "", nil).Code; c != http.StatusNotFound {
		t.Fatalf("unset key: want 404, got %d", c)
	}

	t.Setenv("BCAT_S2_FEST_ADMIN_KEY", "s2-secret-key")
	if c := do(http.MethodGet, "/internal/v1/s2/festival/current", "wrong", nil).Code; c != http.StatusUnauthorized {
		t.Fatalf("wrong key: want 401, got %d", c)
	}

	rec := do(http.MethodGet, "/internal/v1/s2/festival/current", "s2-secret-key", nil)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"id":4064`)) {
		t.Fatalf("current: %d %s", rec.Code, rec.Body.String())
	}

	base := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	plan := map[string]any{
		"id":       4200,
		"teams":    []string{"Ketchup", "Mayo"},
		"announce": base.Format(time.RFC3339),
		"start":    base.Add(24 * time.Hour).Format(time.RFC3339),
		"end":      base.Add(48 * time.Hour).Format(time.RFC3339),
		"result":   base.Add(49 * time.Hour).Format(time.RFC3339),
	}
	raw, _ := json.Marshal(plan)

	if dry := do(http.MethodPost, "/internal/v1/s2/festival/dry-run", "s2-secret-key", raw); dry.Code != 200 || !bytes.Contains(dry.Body.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("dry-run: %d %s", dry.Code, dry.Body.String())
	}
	// Current stays 4064 after dry-run.
	if cur := do(http.MethodGet, "/internal/v1/s2/festival/current", "s2-secret-key", nil); !bytes.Contains(cur.Body.Bytes(), []byte(`"id":4064`)) {
		t.Fatalf("dry-run altered current: %s", cur.Body.String())
	}

	pub := do(http.MethodPost, "/internal/v1/s2/festival/publish", "s2-secret-key", raw)
	if pub.Code != 200 || !bytes.Contains(pub.Body.Bytes(), []byte(`"id":4200`)) {
		t.Fatalf("publish: %d %s", pub.Code, pub.Body.String())
	}

	// Internal dataset view reflects reloaded manifest + file hash.
	t.Setenv("NX_INTERNAL_KEY", "nx-k")
	ds := do(http.MethodGet, "/internal/datasets/"+s2fest.TitleID, "nx-k", nil)
	var pubResp s2fest.BuildResult
	_ = json.Unmarshal(pub.Body.Bytes(), &pubResp)
	if ds.Code != 200 || !bytes.Contains(ds.Body.Bytes(), []byte(pubResp.SHA256)) {
		t.Fatalf("dataset after publish reload: %d %s", ds.Code, ds.Body.String())
	}
}
