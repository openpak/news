// SPDX-License-Identifier: AGPL-3.0-only

// Package t99cup validates, encodes, parses, and publishes Tetris 99 Maximus
// Cup BCAT datasets (title 010040600c5ce000, event_info_02/event.dat).
package t99cup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openpak/news/internal/bcatcontainer"
	"github.com/openpak/news/internal/bcatwrite"
)

const (
	TitleID       = "010040600c5ce000"
	EventInfoPath = "event_info_02/event.dat"
)

var PreservedDirs = []string{"event_asset_02", "theme_data_03"}

// ErrInvalidCup marks invalid Tetris 99 Maximus Cup definitions or event.dat payloads.
var ErrInvalidCup = errors.New("t99cup: invalid cup definition")

// Plan describes one Tetris 99 Maximus Cup schedule for event_info_02/event.dat.
type Plan struct {
	ID          int        `json:"id"`
	Rom         *int       `json:"rom,omitempty"`
	Mode        int        `json:"mode,omitempty"`
	PreviewDate *time.Time `json:"preview_date,omitempty"`
	BeginDate   time.Time  `json:"begin_date"`
	EndDate     time.Time  `json:"end_date"`
	EraseDate   *time.Time `json:"erase_date,omitempty"`
	Condition   string     `json:"condition,omitempty"`
	Reward      string     `json:"reward,omitempty"`
	Locale      string     `json:"locale,omitempty"`
	AreaCode    string     `json:"area_code,omitempty"`
	DefLang     string     `json:"def_lang,omitempty"`
	MatchID     *int       `json:"match_id,omitempty"`
	MovieSkip   *bool      `json:"movie_skip,omitempty"`
	MovieBgm    *bool      `json:"movie_bgm,omitempty"`
	ValidFrom   *time.Time `json:"valid_from,omitempty"`
	ValidUntil  *time.Time `json:"valid_until,omitempty"`
}

// ParsedCup represents one decoded block from event_info_02/event.dat.
type ParsedCup struct {
	ID          uint16 `json:"id"`
	EventCode   string `json:"event_code"`
	Rom         int    `json:"rom"`
	Mode        int    `json:"mode"`
	PreviewUnix int64  `json:"preview_unix,omitempty"`
	BeginUnix   int64  `json:"begin_unix"`
	EndUnix     int64  `json:"end_unix"`
	EraseUnix   int64  `json:"erase_unix"`
	Condition   string `json:"condition,omitempty"`
	Reward      string `json:"reward,omitempty"`
	Locale      string `json:"locale,omitempty"`
	AreaCode    string `json:"area_code,omitempty"`
	DefLang     string `json:"def_lang,omitempty"`
	MatchID     *int   `json:"match_id,omitempty"`
	MovieSkip   bool   `json:"movie_skip,omitempty"`
	MovieBgm    bool   `json:"movie_bgm,omitempty"`
}

// Phase matches the timestamp state machine at main+0xbf94:
// inactive | preview | live | ended.
func (c ParsedCup) Phase(now time.Time) string {
	u := now.UTC().Unix()
	preview := c.PreviewUnix
	if preview <= 0 {
		preview = c.BeginUnix
	}
	switch {
	case u < preview:
		return "scheduled"
	case u < c.BeginUnix:
		return "preview"
	case u < c.EndUnix:
		return "live"
	case u < c.EraseUnix:
		return "ended"
	default:
		return "inactive"
	}
}

// Status describes the on-disk BCAT dataset state for 010040600c5ce000.
type Status struct {
	TitleID        string     `json:"title_id"`
	Active         bool       `json:"active"`
	HasEventDat    bool       `json:"has_event_dat"`
	EventCode      string     `json:"event_code,omitempty"`
	Phase          string     `json:"phase,omitempty"`
	SHA256         string     `json:"sha256,omitempty"`
	Size           int        `json:"size,omitempty"`
	ValidFrom      *time.Time `json:"valid_from,omitempty"`
	ValidUntil     *time.Time `json:"valid_until,omitempty"`
	Cup            *ParsedCup `json:"cup,omitempty"`
	PreservedFiles []string   `json:"preserved_files,omitempty"`
}

// PublishResult summarizes a dry-run or live publish of event_info_02/event.dat.
type PublishResult struct {
	OK             bool       `json:"ok"`
	DryRun         bool       `json:"dry_run"`
	TitleID        string     `json:"title_id"`
	EventPath      string     `json:"event_path"`
	EventCode      string     `json:"event_code"`
	SHA256         string     `json:"sha256"`
	Size           int        `json:"size"`
	ValidFrom      time.Time  `json:"valid_from"`
	ValidUntil     time.Time  `json:"valid_until"`
	Cup            *ParsedCup `json:"cup"`
	PreservedFiles []string   `json:"preserved_files,omitempty"`
}

// DeleteResult summarizes DELETE /internal/v1/t99/cup.
type DeleteResult struct {
	Deleted        bool     `json:"deleted"`
	TitleID        string   `json:"title_id"`
	PreservedFiles []string `json:"preserved_files,omitempty"`
}

func checkDatText(field, val string, maxLen int) error {
	if len(val) > maxLen {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidCup, field, maxLen)
	}
	if strings.ContainsAny(val, "\x00:{}\r\n") {
		return fmt.Errorf("%w: %s contains disallowed control or delimiter character", ErrInvalidCup, field)
	}
	return nil
}

type normalizedPlan struct {
	ID         uint16
	Rom        int
	Mode       int
	Preview    *int64
	Begin      int64
	End        int64
	Erase      int64
	Condition  string
	Reward     string
	Locale     string
	AreaCode   string
	DefLang    string
	MatchID    *int
	MovieSkip  *bool
	MovieBgm   *bool
	ValidFrom  time.Time
	ValidUntil time.Time
}

func normalizePlan(p Plan, now time.Time) (normalizedPlan, error) {
	if p.ID < 1 || p.ID > 65535 {
		return normalizedPlan{}, fmt.Errorf("%w: id must be in 1..65535", ErrInvalidCup)
	}
	rom := 0
	if p.Rom != nil {
		if *p.Rom < 0 || *p.Rom > 1 {
			return normalizedPlan{}, fmt.Errorf("%w: rom must be 0 or 1", ErrInvalidCup)
		}
		rom = *p.Rom
	}
	mode := p.Mode
	if mode == 0 {
		mode = 1
	}
	if mode < 1 {
		return normalizedPlan{}, fmt.Errorf("%w: mode must be >= 1", ErrInvalidCup)
	}
	if p.BeginDate.IsZero() || p.EndDate.IsZero() {
		return normalizedPlan{}, fmt.Errorf("%w: begin_date and end_date are required", ErrInvalidCup)
	}
	beginU := p.BeginDate.UTC().Unix()
	endU := p.EndDate.UTC().Unix()
	if beginU <= 0 || endU <= beginU {
		return normalizedPlan{}, fmt.Errorf("%w: require 0 < begin_date < end_date", ErrInvalidCup)
	}
	eraseTime := p.EndDate.UTC().Add(7 * 24 * time.Hour)
	if p.EraseDate != nil {
		if p.EraseDate.IsZero() {
			return normalizedPlan{}, fmt.Errorf("%w: erase_date cannot be zero", ErrInvalidCup)
		}
		eraseTime = p.EraseDate.UTC()
	}
	eraseU := eraseTime.Unix()
	if eraseU < endU {
		return normalizedPlan{}, fmt.Errorf("%w: erase_date must be >= end_date", ErrInvalidCup)
	}
	var previewU *int64
	effectiveStart := p.BeginDate.UTC()
	if p.PreviewDate != nil {
		if p.PreviewDate.IsZero() {
			return normalizedPlan{}, fmt.Errorf("%w: preview_date cannot be zero", ErrInvalidCup)
		}
		pu := p.PreviewDate.UTC().Unix()
		if pu <= 0 || pu > beginU {
			return normalizedPlan{}, fmt.Errorf("%w: require 0 < preview_date <= begin_date", ErrInvalidCup)
		}
		previewU = &pu
		if p.PreviewDate.UTC().Before(effectiveStart) {
			effectiveStart = p.PreviewDate.UTC()
		}
	}

	if err := checkDatText("condition", p.Condition, 1023); err != nil {
		return normalizedPlan{}, err
	}
	if err := checkDatText("reward", p.Reward, 255); err != nil {
		return normalizedPlan{}, err
	}
	if err := checkDatText("locale", p.Locale, 511); err != nil {
		return normalizedPlan{}, err
	}
	if err := checkDatText("area_code", p.AreaCode, 63); err != nil {
		return normalizedPlan{}, err
	}
	if err := checkDatText("def_lang", p.DefLang, 7); err != nil {
		return normalizedPlan{}, err
	}
	if p.MatchID != nil && (*p.MatchID < 0 || *p.MatchID > 9) {
		return normalizedPlan{}, fmt.Errorf("%w: match_id must be 0..9", ErrInvalidCup)
	}

	validFrom := now.UTC().Add(-time.Minute)
	if startWindow := effectiveStart.Add(-24 * time.Hour); startWindow.Before(validFrom) {
		validFrom = startWindow
	}
	if p.ValidFrom != nil {
		validFrom = p.ValidFrom.UTC()
	}
	validUntil := eraseTime
	if p.ValidUntil != nil {
		validUntil = p.ValidUntil.UTC()
	}
	if !validUntil.After(validFrom) {
		return normalizedPlan{}, fmt.Errorf("%w: valid_until must be after valid_from", ErrInvalidCup)
	}

	return normalizedPlan{
		ID:         uint16(p.ID),
		Rom:        rom,
		Mode:       mode,
		Preview:    previewU,
		Begin:      beginU,
		End:        endU,
		Erase:      eraseU,
		Condition:  p.Condition,
		Reward:     p.Reward,
		Locale:     p.Locale,
		AreaCode:   p.AreaCode,
		DefLang:    p.DefLang,
		MatchID:    p.MatchID,
		MovieSkip:  p.MovieSkip,
		MovieBgm:   p.MovieBgm,
		ValidFrom:  validFrom,
		ValidUntil: validUntil,
	}, nil
}

// Encode serializes p into event_info_02/event.dat ({Key:Value\x00...})
// and verifies round-trip parsing against the v2.6.0 parser rules.
func Encode(p Plan) ([]byte, *ParsedCup, error) {
	return encodeWithNow(p, time.Now().UTC())
}

func encodeWithNow(p Plan, now time.Time) ([]byte, *ParsedCup, error) {
	n, err := normalizePlan(p, now)
	if err != nil {
		return nil, nil, err
	}

	var buf bytes.Buffer
	writeKV := func(k, v string) {
		buf.WriteString(k)
		buf.WriteByte(':')
		buf.WriteString(v)
		buf.WriteByte(0)
	}
	buf.WriteByte('{')
	writeKV("Id", strconv.Itoa(int(n.ID)))
	writeKV("Rom", strconv.Itoa(n.Rom))
	writeKV("Mode", strconv.Itoa(n.Mode))
	if n.Preview != nil {
		writeKV("PreviewDate", strconv.FormatInt(*n.Preview, 10))
	}
	writeKV("BeginDate", strconv.FormatInt(n.Begin, 10))
	writeKV("EndDate", strconv.FormatInt(n.End, 10))
	writeKV("EraseDate", strconv.FormatInt(n.Erase, 10))
	if n.Condition != "" {
		writeKV("Condition", n.Condition)
	}
	if n.Reward != "" {
		writeKV("Reward", n.Reward)
	}
	if n.Locale != "" {
		writeKV("Locale", n.Locale)
	}
	if n.AreaCode != "" {
		writeKV("AreaCode", n.AreaCode)
	}
	if n.DefLang != "" {
		writeKV("DefLang", n.DefLang)
	}
	if n.MatchID != nil {
		writeKV("MatchID", strconv.Itoa(*n.MatchID))
	}
	if n.MovieSkip != nil {
		if *n.MovieSkip {
			writeKV("MovieSkip", "1")
		} else {
			writeKV("MovieSkip", "0")
		}
	}
	if n.MovieBgm != nil {
		if *n.MovieBgm {
			writeKV("MovieBgm", "1")
		} else {
			writeKV("MovieBgm", "0")
		}
	}
	buf.WriteByte('}')

	out := buf.Bytes()
	if len(out) > bcatcontainer.MaxPayload {
		return nil, nil, fmt.Errorf("%w: event.dat exceeds max payload", ErrInvalidCup)
	}
	parsed, err := Parse(out)
	if err != nil {
		return nil, nil, fmt.Errorf("t99cup: round-trip parse failed: %w", err)
	}
	if len(parsed) != 1 || parsed[0].ID != n.ID || parsed[0].BeginUnix != n.Begin || parsed[0].EndUnix != n.End || parsed[0].EraseUnix != n.Erase {
		return nil, nil, errors.New("t99cup: round-trip verification mismatch")
	}
	return out, &parsed[0], nil
}

// Parse parses one or more {Key:Value\x00...} blocks matching Tetris 99 v2.6.0 main+0xb150.
func Parse(data []byte) ([]ParsedCup, error) {
	if len(data) == 0 || data[0] != '{' {
		return nil, fmt.Errorf("%w: event.dat must start with '{'", ErrInvalidCup)
	}
	var out []ParsedCup
	i := 0
	for i < len(data) {
		if data[i] != '{' {
			return nil, fmt.Errorf("%w: unexpected byte %q at %d", ErrInvalidCup, data[i], i)
		}
		i++
		var cup ParsedCup
		seen := map[string]bool{}
		reqCount := 0
		for {
			if i >= len(data) {
				return nil, fmt.Errorf("%w: unterminated event block", ErrInvalidCup)
			}
			if data[i] == '}' {
				i++
				break
			}
			colon := bytes.IndexByte(data[i:], ':')
			if colon < 0 {
				return nil, fmt.Errorf("%w: missing ':' in block entry", ErrInvalidCup)
			}
			key := string(data[i : i+colon])
			i += colon + 1
			nul := bytes.IndexByte(data[i:], 0)
			if nul < 0 {
				return nil, fmt.Errorf("%w: missing NUL terminator for key %q", ErrInvalidCup, key)
			}
			val := string(data[i : i+nul])
			i += nul + 1

			switch key {
			case "Id":
				v, err := strconv.Atoi(val)
				if err != nil || v < 1 || v > 65535 {
					return nil, fmt.Errorf("%w: invalid Id %q", ErrInvalidCup, val)
				}
				cup.ID = uint16(v)
				cup.EventCode = fmt.Sprintf("ev%04d", cup.ID)
				if !seen[key] {
					reqCount++
				}
			case "Rom":
				v, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid Rom %q", ErrInvalidCup, val)
				}
				cup.Rom = v
				if !seen[key] {
					reqCount++
				}
			case "Mode":
				v, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid Mode %q", ErrInvalidCup, val)
				}
				cup.Mode = v
				if !seen[key] {
					reqCount++
				}
			case "PreviewDate":
				v, err := strconv.ParseInt(val, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid PreviewDate %q", ErrInvalidCup, val)
				}
				cup.PreviewUnix = v
			case "BeginDate":
				v, err := strconv.ParseInt(val, 10, 64)
				if err != nil || v <= 0 {
					return nil, fmt.Errorf("%w: invalid BeginDate %q", ErrInvalidCup, val)
				}
				cup.BeginUnix = v
				if !seen[key] {
					reqCount++
				}
			case "EndDate":
				v, err := strconv.ParseInt(val, 10, 64)
				if err != nil || v <= 0 {
					return nil, fmt.Errorf("%w: invalid EndDate %q", ErrInvalidCup, val)
				}
				cup.EndUnix = v
				if !seen[key] {
					reqCount++
				}
			case "EraseDate":
				v, err := strconv.ParseInt(val, 10, 64)
				if err != nil || v <= 0 {
					return nil, fmt.Errorf("%w: invalid EraseDate %q", ErrInvalidCup, val)
				}
				cup.EraseUnix = v
				if !seen[key] {
					reqCount++
				}
			case "Condition":
				if len(val) > 1023 {
					return nil, fmt.Errorf("%w: Condition exceeds 1023 bytes", ErrInvalidCup)
				}
				cup.Condition = val
			case "Reward":
				if len(val) > 255 {
					return nil, fmt.Errorf("%w: Reward exceeds 255 bytes", ErrInvalidCup)
				}
				cup.Reward = val
			case "Locale":
				if len(val) > 511 {
					return nil, fmt.Errorf("%w: Locale exceeds 511 bytes", ErrInvalidCup)
				}
				cup.Locale = val
			case "AreaCode":
				if len(val) > 63 {
					return nil, fmt.Errorf("%w: AreaCode exceeds 63 bytes", ErrInvalidCup)
				}
				cup.AreaCode = val
			case "DefLang":
				if len(val) > 7 {
					return nil, fmt.Errorf("%w: DefLang exceeds 7 bytes", ErrInvalidCup)
				}
				cup.DefLang = val
			case "MatchID":
				v, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid MatchID %q", ErrInvalidCup, val)
				}
				m := ((v % 10) + 10) % 10
				cup.MatchID = &m
			case "MovieSkip":
				v, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid MovieSkip %q", ErrInvalidCup, val)
				}
				cup.MovieSkip = v != 0
			case "MovieBgm":
				v, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid MovieBgm %q", ErrInvalidCup, val)
				}
				cup.MovieBgm = v != 0
			}
			seen[key] = true
		}
		if reqCount != 6 {
			return nil, fmt.Errorf("%w: missing required fields (got %d/6)", ErrInvalidCup, reqCount)
		}
		if cup.AreaCode == "" {
			cup.AreaCode = "_def"
		}
		if cup.PreviewUnix == 0 {
			cup.PreviewUnix = cup.BeginUnix
		}
		out = append(out, cup)
	}
	return out, nil
}

// Runner serializes status checks, dry-runs, atomic publishes, and deletes for 010040600c5ce000.
type Runner struct {
	mu     sync.Mutex
	root   string
	reload func() error
}

// NewRunner returns a single-flight Maximus Cup publisher rooted at root.
func NewRunner(root string, reload func() error) *Runner {
	return &Runner{root: root, reload: reload}
}

func (r *Runner) Status() (Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	st := Status{TitleID: TitleID}
	preserved, err := bcatwrite.ReadDirFiles(r.root, TitleID, PreservedDirs...)
	if err != nil {
		return st, err
	}
	for rel := range preserved {
		st.PreservedFiles = append(st.PreservedFiles, rel)
	}
	sort.Strings(st.PreservedFiles)

	mf, err := bcatwrite.ReadManifest(r.root, TitleID)
	if err == nil {
		st.Active = true
		vf, vu := mf.ValidFrom, mf.ValidUntil
		st.ValidFrom = &vf
		st.ValidUntil = &vu
	} else if !os.IsNotExist(err) {
		return st, err
	}

	raw, err := bcatwrite.ReadFile(r.root, TitleID, EventInfoPath)
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.HasEventDat = true
	st.Size = len(raw)
	sum := sha256.Sum256(raw)
	st.SHA256 = hex.EncodeToString(sum[:])
	if cups, err := Parse(raw); err == nil && len(cups) > 0 {
		c := cups[0]
		st.Cup = &c
		st.EventCode = c.EventCode
		st.Phase = c.Phase(time.Now().UTC())
	}
	return st, nil
}

func (r *Runner) Publish(p Plan, dryRun bool) (PublishResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now().UTC()
	n, err := normalizePlan(p, now)
	if err != nil {
		return PublishResult{}, err
	}
	dat, parsed, err := encodeWithNow(p, now)
	if err != nil {
		return PublishResult{}, err
	}
	preserved, err := bcatwrite.ReadDirFiles(r.root, TitleID, PreservedDirs...)
	if err != nil {
		return PublishResult{}, err
	}
	var preservedNames []string
	for rel := range preserved {
		preservedNames = append(preservedNames, rel)
	}
	sort.Strings(preservedNames)

	sum := sha256.Sum256(dat)
	res := PublishResult{
		OK:             true,
		DryRun:         dryRun,
		TitleID:        TitleID,
		EventPath:      EventInfoPath,
		EventCode:      parsed.EventCode,
		SHA256:         hex.EncodeToString(sum[:]),
		Size:           len(dat),
		ValidFrom:      n.ValidFrom,
		ValidUntil:     n.ValidUntil,
		Cup:            parsed,
		PreservedFiles: preservedNames,
	}
	if dryRun {
		return res, nil
	}

	files := make(map[string][]byte, len(preserved)+1)
	for rel, b := range preserved {
		files[rel] = b
	}
	files[EventInfoPath] = dat
	meta := map[string]any{
		"kind":       "t99_maximus_cup",
		"event_id":   parsed.ID,
		"event_code": parsed.EventCode,
		"updated_at": now,
	}
	if _, err := bcatwrite.WriteTitleDataset(r.root, TitleID, n.ValidFrom, n.ValidUntil, files, meta); err != nil {
		return PublishResult{}, err
	}
	if r.reload != nil {
		if err := r.reload(); err != nil {
			return PublishResult{}, err
		}
	}
	return res, nil
}

func (r *Runner) Delete() (DeleteResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	preserved, err := bcatwrite.ReadDirFiles(r.root, TitleID, PreservedDirs...)
	if err != nil {
		return DeleteResult{}, err
	}
	var preservedNames []string
	for rel := range preserved {
		preservedNames = append(preservedNames, rel)
	}
	sort.Strings(preservedNames)

	existed := false
	if _, err := bcatwrite.ReadFile(r.root, TitleID, EventInfoPath); err == nil {
		existed = true
	}

	if len(preserved) > 0 {
		now := time.Now().UTC()
		vf := now.Add(-time.Minute)
		vu := now.Add(365 * 24 * time.Hour)
		if mf, err := bcatwrite.ReadManifest(r.root, TitleID); err == nil && mf.ValidUntil.After(vf) {
			vf = mf.ValidFrom
			vu = mf.ValidUntil
		}
		if _, err := bcatwrite.WriteTitleDataset(r.root, TitleID, vf, vu, preserved, map[string]any{"kind": "t99_maximus_cup", "deleted": true}); err != nil {
			return DeleteResult{}, err
		}
		if r.reload != nil {
			if err := r.reload(); err != nil {
				return DeleteResult{}, err
			}
		}
		return DeleteResult{Deleted: existed, TitleID: TitleID, PreservedFiles: preservedNames}, nil
	}

	removed, err := bcatwrite.RemoveTitleDataset(r.root, TitleID)
	if err != nil {
		return DeleteResult{}, err
	}
	if removed && r.reload != nil {
		if err := r.reload(); err != nil {
			return DeleteResult{}, err
		}
	}
	return DeleteResult{Deleted: removed, TitleID: TitleID}, nil
}
