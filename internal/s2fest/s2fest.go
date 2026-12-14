// SPDX-License-Identifier: AGPL-3.0-only

// Package s2fest reads, dry-runs, and atomically updates Splatoon 2's native BCAT
// fesdata/Festival.byaml inside the 0100f8f0000a2000 dataset directory.
package s2fest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/openpak/news/internal/byml"
)

const (
	TitleID      = "0100f8f0000a2000"
	FestivalPath = "fesdata/Festival.byaml"
	s2TimeFormat = "2006-01-02T15:04:05+00:00"
)

// ErrBadPlan marks invalid Splatoon 2 Splatfest schedule requests.
var ErrBadPlan = errors.New("invalid splatoon 2 splatfest plan")

// Plan defines a scheduled Splatoon 2 Splatfest rendered over the deployed template.
type Plan struct {
	ID           int          `json:"id"`
	Teams        []string     `json:"teams"`
	Colors       [][4]float32 `json:"colors,omitempty"`
	SpecialStage *int         `json:"special_stage,omitempty"`
	Announce     time.Time    `json:"announce"`
	Start        time.Time    `json:"start"`
	End          time.Time    `json:"end"`
	Result       time.Time    `json:"result"`
}

// TeamInfo describes one decoded team entry inside fesdata/Festival.byaml.
type TeamInfo struct {
	Index     int        `json:"index"`
	Name      string     `json:"name"`
	ShortName string     `json:"short_name"`
	Color     [4]float32 `json:"color,omitempty"`
}

// Current represents the active Splatoon 2 Festival.byaml schedule on disk.
type Current struct {
	ID           int        `json:"id"`
	Version      int        `json:"version"`
	Teams        []TeamInfo `json:"teams"`
	SpecialStage int        `json:"special_stage"`
	Announce     time.Time  `json:"announce"`
	Start        time.Time  `json:"start"`
	End          time.Time  `json:"end"`
	Result       time.Time  `json:"result"`
}

// BuildResult summarizes a validated dry-run or published Festival.byaml build.
type BuildResult struct {
	OK       bool     `json:"ok"`
	Bytes    int      `json:"bytes"`
	SHA256   string   `json:"sha256"`
	Festival *Current `json:"festival"`
}

// Validate checks plan ID, team labels, optional colors/special stage, and timestamps.
func (p *Plan) Validate() error {
	if p == nil {
		return fmt.Errorf("%w: plan is required", ErrBadPlan)
	}
	if p.ID <= 0 {
		return fmt.Errorf("%w: festival id must be a positive integer", ErrBadPlan)
	}
	if len(p.Teams) != 2 {
		return fmt.Errorf("%w: exactly two teams are required", ErrBadPlan)
	}
	seen := map[string]bool{}
	for i, raw := range p.Teams {
		t := strings.TrimSpace(raw)
		for _, r := range t {
			if unicode.IsControl(r) {
				return fmt.Errorf("%w: team %d contains control characters", ErrBadPlan, i+1)
			}
		}
		if t == "" || utf8.RuneCountInString(t) > 12 || len(t) > 12 {
			return fmt.Errorf("%w: team %d must be 1..12 characters", ErrBadPlan, i+1)
		}
		low := strings.ToLower(t)
		if seen[low] {
			return fmt.Errorf("%w: duplicate team %q", ErrBadPlan, t)
		}
		seen[low] = true
		p.Teams[i] = t
	}
	if len(p.Colors) != 0 && len(p.Colors) != 2 {
		return fmt.Errorf("%w: colors must provide 0 or 2 RGBA tuples", ErrBadPlan)
	}
	for i, c := range p.Colors {
		for _, ch := range c {
			if math.IsNaN(float64(ch)) || math.IsInf(float64(ch), 0) || ch < 0 || ch > 1 {
				return fmt.Errorf("%w: team %d color channels must be between 0 and 1", ErrBadPlan, i+1)
			}
		}
	}
	if p.SpecialStage != nil {
		st := *p.SpecialStage
		if st != -1 && st != 9999 && (st < 0 || st > 23) {
			return fmt.Errorf("%w: special_stage must be 0..23, -1, or 9999", ErrBadPlan)
		}
	}
	if p.Announce.IsZero() || !p.Announce.Before(p.Start) || !p.Start.Before(p.End) || !p.End.Before(p.Result) {
		return fmt.Errorf("%w: timestamps must satisfy announce < start < end < result", ErrBadPlan)
	}
	return nil
}

func festivalFilePath(root string) string {
	return filepath.Join(root, TitleID, "files", "fesdata", "Festival.byaml")
}

func manifestPath(root string) string {
	return filepath.Join(root, TitleID, "manifest.json")
}

func toInt(v any) int {
	switch n := v.(type) {
	case int32:
		return int(n)
	case uint32:
		return int(n)
	case int:
		return n
	default:
		return 0
	}
}

func parseTimeField(m byml.Hash, key string) (time.Time, error) {
	s, _ := m[key].(string)
	if s == "" {
		return time.Time{}, fmt.Errorf("missing Time.%s", key)
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid Time.%s %q", key, s)
}

func parseColor(v any) [4]float32 {
	var out [4]float32
	arr, ok := v.([]any)
	if !ok || len(arr) != 4 {
		return out
	}
	for i := 0; i < 4; i++ {
		if f, ok := arr[i].(float32); ok {
			out[i] = f
		}
	}
	return out
}

func pickLocaleString(v any) string {
	h, ok := v.(byml.Hash)
	if !ok {
		return ""
	}
	for _, k := range []string{"USen", "EUen", "JPja"} {
		if s, _ := h[k].(string); s != "" {
			return s
		}
	}
	for _, raw := range h {
		if s, _ := raw.(string); s != "" {
			return s
		}
	}
	return ""
}

// Parse decodes raw Festival.byaml bytes into a normalized Current summary.
func Parse(data []byte) (*Current, error) {
	decoded, err := byml.Decode(data)
	if err != nil {
		return nil, err
	}
	root, ok := decoded.(byml.Hash)
	if !ok {
		return nil, errors.New("s2fest: root is not a BYAML hash")
	}
	tMap, ok := root["Time"].(byml.Hash)
	if !ok {
		return nil, errors.New("s2fest: missing Time hash")
	}
	announce, err := parseTimeField(tMap, "Announce")
	if err != nil {
		return nil, err
	}
	start, err := parseTimeField(tMap, "Start")
	if err != nil {
		return nil, err
	}
	end, err := parseTimeField(tMap, "End")
	if err != nil {
		return nil, err
	}
	result, err := parseTimeField(tMap, "Result")
	if err != nil {
		return nil, err
	}
	cur := &Current{
		ID:           toInt(root["FestivalId"]),
		Version:      toInt(root["Version"]),
		SpecialStage: toInt(root["SpecialStage"]),
		Announce:     announce,
		Start:        start,
		End:          end,
		Result:       result,
	}
	if teams, ok := root["Teams"].([]any); ok {
		for i := 0; i < len(teams) && i < 2; i++ {
			tm, ok := teams[i].(byml.Hash)
			if !ok {
				continue
			}
			cur.Teams = append(cur.Teams, TeamInfo{
				Index:     i,
				Name:      pickLocaleString(tm["Name"]),
				ShortName: pickLocaleString(tm["ShortName"]),
				Color:     parseColor(tm["Color"]),
			})
		}
	}
	return cur, nil
}

// ReadCurrent reads and decodes fesdata/Festival.byaml under root, returning nil cleanly if missing.
func ReadCurrent(root string) (*Current, error) {
	b, err := os.ReadFile(festivalFilePath(root))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Build transforms templateBytes with plan and verifies a full BYAML round-trip.
func Build(templateBytes []byte, plan Plan) ([]byte, *Current, error) {
	if err := plan.Validate(); err != nil {
		return nil, nil, err
	}
	decoded, err := byml.Decode(templateBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("decode template: %w", err)
	}
	fest, ok := decoded.(byml.Hash)
	if !ok {
		return nil, nil, errors.New("s2fest: template root is not a BYAML hash")
	}

	fest["FestivalId"] = int32(plan.ID)
	tMap, ok := fest["Time"].(byml.Hash)
	if !ok {
		return nil, nil, errors.New("s2fest: template missing Time hash")
	}
	for k, v := range map[string]time.Time{
		"Announce": plan.Announce,
		"Start":    plan.Start,
		"End":      plan.End,
		"Result":   plan.Result,
	} {
		tMap[k] = v.UTC().Format(s2TimeFormat)
	}

	if plan.SpecialStage != nil {
		fest["SpecialStage"] = int32(*plan.SpecialStage)
	}

	teams, ok := fest["Teams"].([]any)
	if !ok || len(teams) < 2 {
		return nil, nil, errors.New("s2fest: template missing Teams entries")
	}
	for i := 0; i < 2; i++ {
		tm, ok := teams[i].(byml.Hash)
		if !ok {
			return nil, nil, fmt.Errorf("s2fest: template team %d is not a hash", i)
		}
		for _, field := range []string{"Name", "ShortName"} {
			names, ok := tm[field].(byml.Hash)
			if !ok {
				return nil, nil, fmt.Errorf("s2fest: template team %d missing %s", i, field)
			}
			for lang := range names {
				names[lang] = plan.Teams[i]
			}
		}
		if len(plan.Colors) == 2 {
			c := plan.Colors[i]
			tm["Color"] = []any{c[0], c[1], c[2], c[3]}
		}
	}

	newsList, ok := fest["News"].([]any)
	if !ok {
		return nil, nil, errors.New("s2fest: template missing News list")
	}
	for _, entry := range newsList {
		nHash, ok := entry.(byml.Hash)
		if !ok {
			continue
		}
		nt, _ := nHash["NewsType"].(string)
		var message string
		switch nt {
		case "Announce":
			message = fmt.Sprintf("%s vs %s!", plan.Teams[0], plan.Teams[1])
		case "Start":
			message = "Splatfest has begun!"
		case "ResultA":
			message = fmt.Sprintf("%s wins!", plan.Teams[0])
		case "ResultB":
			message = fmt.Sprintf("%s wins!", plan.Teams[1])
		default:
			return nil, nil, fmt.Errorf("s2fest: unsupported NewsType %q", nt)
		}
		for lang, raw := range nHash {
			if lang == "NewsType" {
				continue
			}
			lines, ok := raw.([]any)
			if !ok || len(lines) == 0 {
				continue
			}
			first, ok := lines[0].(byml.Hash)
			if !ok {
				continue
			}
			first["Text"] = message
			nHash[lang] = []any{first}
		}
	}

	out, err := byml.Encode(fest)
	if err != nil {
		return nil, nil, fmt.Errorf("encode festival byaml: %w", err)
	}
	cur, err := Parse(out)
	if err != nil {
		return nil, nil, fmt.Errorf("round-trip parse: %w", err)
	}
	if cur.ID != plan.ID || len(cur.Teams) < 2 || cur.Teams[0].ShortName != plan.Teams[0] || cur.Teams[1].ShortName != plan.Teams[1] {
		return nil, nil, errors.New("s2fest: festival round-trip verification failed")
	}
	return out, cur, nil
}

// Runner serializes dry-runs and atomic publishes against a datasets root directory.
type Runner struct {
	mu     sync.Mutex
	root   string
	reload func() error
}

// NewRunner returns a single-flight Splatfest builder/publisher for root.
func NewRunner(root string, reload func() error) *Runner {
	return &Runner{root: root, reload: reload}
}

// Current reads the current fesdata/Festival.byaml on disk.
func (r *Runner) Current() (*Current, error) {
	return ReadCurrent(r.root)
}

// DryRun encodes Festival.byaml against the current dataset template without modifying disk state.
func (r *Runner) DryRun(plan Plan) (*BuildResult, error) {
	tpl, err := os.ReadFile(festivalFilePath(r.root))
	if err != nil {
		return nil, fmt.Errorf("read template %s: %w", FestivalPath, err)
	}
	out, cur, err := Build(tpl, plan)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(out)
	return &BuildResult{
		OK:       true,
		Bytes:    len(out),
		SHA256:   hex.EncodeToString(sum[:]),
		Festival: cur,
	}, nil
}

// Publish atomically writes fesdata/Festival.byaml, updates 0100f8f0000a2000/manifest.json, and reloads bcatserve.
func (r *Runner) Publish(plan Plan) (*BuildResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	festPath := festivalFilePath(r.root)
	tpl, err := os.ReadFile(festPath)
	if err != nil {
		return nil, fmt.Errorf("read template %s: %w", FestivalPath, err)
	}
	out, cur, err := Build(tpl, plan)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(out)
	shaHex := hex.EncodeToString(sum[:])

	mPath := manifestPath(r.root)
	mRaw, err := os.ReadFile(mPath)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	var mf map[string]any
	if err := json.Unmarshal(mRaw, &mf); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	files, ok := mf["files"].([]any)
	if !ok {
		return nil, errors.New("s2fest: manifest missing files array")
	}
	updatedEntry := false
	for _, raw := range files {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if p, _ := entry["path"].(string); p == FestivalPath {
			entry["size"] = len(out)
			entry["sha256"] = shaHex
			updatedEntry = true
			break
		}
	}
	if !updatedEntry {
		return nil, fmt.Errorf("s2fest: manifest missing %s entry", FestivalPath)
	}
	wantUntil := plan.Result.UTC().Add(24 * time.Hour)
	if vuRaw, _ := mf["valid_until"].(string); vuRaw != "" {
		if vu, perr := time.Parse(time.RFC3339, vuRaw); perr != nil || wantUntil.After(vu) {
			mf["valid_until"] = wantUntil.Format(time.RFC3339)
		}
	} else {
		mf["valid_until"] = wantUntil.Format(time.RFC3339)
	}
	mOut, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal manifest: %w", err)
	}
	mOut = append(mOut, '\n')

	if err := writeAtomic(festPath, out); err != nil {
		return nil, fmt.Errorf("write %s: %w", FestivalPath, err)
	}
	if err := writeAtomic(mPath, mOut); err != nil {
		return nil, fmt.Errorf("write manifest: %w", err)
	}
	if r.reload != nil {
		if err := r.reload(); err != nil {
			return nil, fmt.Errorf("reload datasets: %w", err)
		}
	}
	return &BuildResult{
		OK:       true,
		Bytes:    len(out),
		SHA256:   shaHex,
		Festival: cur,
	}, nil
}

func writeAtomic(target string, data []byte) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
