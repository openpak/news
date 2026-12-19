// SPDX-License-Identifier: AGPL-3.0-only
package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/openpak/news/internal/byml"
	"github.com/openpak/news/internal/s2fest"
)

const (
	s2ScheduleTimeFmt = "2006-01-02T15:04:05"
	s2VSPhaseDuration = 2 * time.Hour
)

type s2ModeSlot struct {
	Rule   string   `json:"rule"`
	Stages [2]int32 `json:"stages"`
}

type s2VSPhase struct {
	Start   time.Time  `json:"start"`
	End     time.Time  `json:"end"`
	Regular s2ModeSlot `json:"regular"`
	Ranked  s2ModeSlot `json:"ranked"`
	League  s2ModeSlot `json:"league"`
}

type s2CoopShift struct {
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	StageID      int32     `json:"stage_id"`
	Weapons      []int32   `json:"weapons"`
	RareWeaponID int32     `json:"rare_weapon_id"`
}

type s2SchedulesResponse struct {
	Game        string          `json:"game"`
	GeneratedAt time.Time       `json:"generated_at"`
	VS          []s2VSPhase     `json:"vs"`
	Coop        []s2CoopShift   `json:"coop"`
	Festival    *s2fest.Current `json:"festival"`
}

func registerS2Schedules(mux *http.ServeMux, root string, nowFn func() time.Time) {
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	runner := s2fest.NewRunner(root, nil)
	mux.HandleFunc("GET /api/v1/s2/schedules.json", func(w http.ResponseWriter, r *http.Request) {
		limit := 12
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 24 {
				limit = n
			}
		}
		now := nowFn().UTC()
		vs := readS2VSSchedules(root, now, limit)
		coop := readS2CoopSchedules(root, now, 8)
		fest, _ := runner.Current()

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		_ = json.NewEncoder(w).Encode(s2SchedulesResponse{
			Game:        "s2",
			GeneratedAt: now,
			VS:          vs,
			Coop:        coop,
			Festival:    fest,
		})
	})
}

func parseS2ScheduleTime(s string) (time.Time, bool) {
	for _, layout := range []string{s2ScheduleTimeFmt, time.RFC3339, "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func s2BymlInt32(v any) int32 {
	switch n := v.(type) {
	case int32:
		return n
	case uint32:
		return int32(n)
	case int:
		return int32(n)
	default:
		return 0
	}
}

func parseS2ModeSlot(v any) s2ModeSlot {
	h, _ := v.(byml.Hash)
	rule, _ := h["Rule"].(string)
	return s2ModeSlot{
		Rule:   rule,
		Stages: [2]int32{s2BymlInt32(h["MapID0"]), s2BymlInt32(h["MapID1"])},
	}
}

func readS2VSSchedules(root string, now time.Time, limit int) []s2VSPhase {
	path := filepath.Join(root, s2fest.TitleID, "files", "vsdata", "VSSetting_0.byaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return []s2VSPhase{}
	}
	doc, err := byml.Decode(raw)
	if err != nil {
		return []s2VSPhase{}
	}
	h, ok := doc.(byml.Hash)
	if !ok {
		return []s2VSPhase{}
	}
	phases, _ := h["Phases"].([]any)
	out := make([]s2VSPhase, 0, limit)
	for _, p := range phases {
		ph, ok := p.(byml.Hash)
		if !ok {
			continue
		}
		dt, _ := ph["DateTime"].(string)
		start, ok := parseS2ScheduleTime(dt)
		if !ok {
			continue
		}
		end := start.Add(s2VSPhaseDuration)
		if !end.After(now) {
			continue
		}
		out = append(out, s2VSPhase{
			Start:   start,
			End:     end,
			Regular: parseS2ModeSlot(ph["Regular"]),
			Ranked:  parseS2ModeSlot(ph["Gachi"]),
			League:  parseS2ModeSlot(ph["League"]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func readS2CoopSchedules(root string, now time.Time, limit int) []s2CoopShift {
	path := filepath.Join(root, s2fest.TitleID, "files", "coopdata", "CoopSetting.byaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return []s2CoopShift{}
	}
	doc, err := byml.Decode(raw)
	if err != nil {
		return []s2CoopShift{}
	}
	h, ok := doc.(byml.Hash)
	if !ok {
		return []s2CoopShift{}
	}
	phases, _ := h["Phases"].([]any)
	out := make([]s2CoopShift, 0, limit)
	for _, p := range phases {
		ph, ok := p.(byml.Hash)
		if !ok {
			continue
		}
		stStr, _ := ph["StartDateTime"].(string)
		enStr, _ := ph["EndDateTime"].(string)
		start, ok1 := parseS2ScheduleTime(stStr)
		end, ok2 := parseS2ScheduleTime(enStr)
		if !ok1 || !ok2 || !end.After(now) {
			continue
		}
		ws, _ := ph["WeaponSets"].([]any)
		weapons := make([]int32, 0, len(ws))
		for _, w := range ws {
			weapons = append(weapons, s2BymlInt32(w))
		}
		out = append(out, s2CoopShift{
			Start:        start,
			End:          end,
			StageID:      s2BymlInt32(ph["StageID"]),
			Weapons:      weapons,
			RareWeaponID: s2BymlInt32(ph["RareWeaponID"]),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
