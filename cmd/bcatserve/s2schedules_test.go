// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openpak/news/internal/byml"
	"github.com/openpak/news/internal/s2fest"
)

func TestS2SchedulesEndpoint(t *testing.T) {
	root := t.TempDir()
	filesDir := filepath.Join(root, s2fest.TitleID, "files")
	if err := os.MkdirAll(filepath.Join(filesDir, "vsdata"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(filesDir, "coopdata"), 0o755); err != nil {
		t.Fatal(err)
	}

	vsDoc := byml.Hash{
		"Phases": []any{
			byml.Hash{
				"DateTime": "2026-12-19T02:00:00",
				"Regular":  byml.Hash{"Rule": "cPnt", "MapID0": int32(0), "MapID1": int32(1)},
				"Gachi":    byml.Hash{"Rule": "cVar", "MapID0": int32(2), "MapID1": int32(3)},
				"League":   byml.Hash{"Rule": "cVlf", "MapID0": int32(4), "MapID1": int32(5)},
			},
			byml.Hash{
				"DateTime": "2026-12-19T06:00:00",
				"Regular":  byml.Hash{"Rule": "cPnt", "MapID0": int32(6), "MapID1": int32(7)},
				"Gachi":    byml.Hash{"Rule": "cVgl", "MapID0": int32(8), "MapID1": int32(9)},
				"League":   byml.Hash{"Rule": "cVcl", "MapID0": int32(10), "MapID1": int32(11)},
			},
			byml.Hash{
				"DateTime": "2026-12-19T08:00:00",
				"Regular":  byml.Hash{"Rule": "cPnt", "MapID0": int32(12), "MapID1": int32(13)},
				"Gachi":    byml.Hash{"Rule": "cVar", "MapID0": int32(14), "MapID1": int32(15)},
				"League":   byml.Hash{"Rule": "cVlf", "MapID0": int32(16), "MapID1": int32(17)},
			},
		},
	}
	vsBytes, err := byml.Encode(vsDoc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filesDir, "vsdata", "VSSetting_0.byaml"), vsBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	coopDoc := byml.Hash{
		"Phases": []any{
			byml.Hash{
				"StartDateTime": "2026-12-16T00:00:00",
				"EndDateTime":   "2026-12-17T12:00:00",
				"StageID":       int32(5000),
				"RareWeaponID":  int32(20000),
				"WeaponSets":    []any{int32(10), int32(40), int32(1010), int32(2010)},
			},
			byml.Hash{
				"StartDateTime": "2026-12-19T00:00:00",
				"EndDateTime":   "2026-12-20T12:00:00",
				"StageID":       int32(5001),
				"RareWeaponID":  int32(20010),
				"WeaponSets":    []any{int32(-1), int32(-1), int32(-1), int32(-1)},
			},
		},
	}
	coopBytes, err := byml.Encode(coopDoc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filesDir, "coopdata", "CoopSetting.byaml"), coopBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 19, 6, 30, 0, 0, time.UTC)
	mux := http.NewServeMux()
	registerS2Schedules(mux, root, func() time.Time { return now })

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/s2/schedules.json?limit=2", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got s2SchedulesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Game != "s2" {
		t.Fatalf("game=%q", got.Game)
	}
	if len(got.VS) != 2 || got.VS[0].Ranked.Rule != "cVgl" || got.VS[0].League.Stages != [2]int32{10, 11} {
		t.Fatalf("unexpected VS: %+v", got.VS)
	}
	if len(got.Coop) != 1 || got.Coop[0].StageID != 5001 || len(got.Coop[0].Weapons) != 4 || got.Coop[0].RareWeaponID != 20010 {
		t.Fatalf("unexpected Coop: %+v", got.Coop)
	}
}
