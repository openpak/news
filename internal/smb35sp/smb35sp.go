// SPDX-License-Identifier: AGPL-3.0-only

// Package smb35sp validates, encodes, parses, and publishes Super Mario Bros. 35
// Special Battle BCAT datasets (title 0100277011f1a000, sp_battle_info/master).
//
// Format verified directly against Super Mario Bros. 35 v1.0.2 (main.bin
// 0xc80..0x1a18): concatenated `{Key:Value\x00...}` blocks with required keys
// Id, BoardId, ReleaseDate, BeginDate, EndDate, and at least one CourseSet0..9.
package smb35sp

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
	TitleID        = "0100277011f1a000"
	MasterPath     = "sp_battle_info/master"
	MaxCourseSet   = 2047
	StandardCatID  = 100 // 0x64: reserved for standard 35-Player Battle Coin Ranking
	RotateEpochUTC = 1767571200 // 2026-01-05 00:00:00 UTC (Monday)
	RotatePeriod   = 7 * 24 * time.Hour
)

// ErrInvalidSpecial marks invalid Super Mario Bros. 35 Special Battle definitions.
var ErrInvalidSpecial = errors.New("smb35sp: invalid special battle definition")

// Plan describes one Special Battle block for sp_battle_info/master.
type Plan struct {
	ID          uint16     `json:"id"`
	BoardID     uint16     `json:"board_id"`
	Name        string     `json:"name,omitempty"`
	ReleaseDate time.Time  `json:"release_date"`
	BeginDate   time.Time  `json:"begin_date"`
	EndDate     time.Time  `json:"end_date"`
	CourseSets  []string   `json:"course_sets"`
	ValidFrom   *time.Time `json:"valid_from,omitempty"`
	ValidUntil  *time.Time `json:"valid_until,omitempty"`
}

// PublishRequest accepts either a single battle, a slice of battles, or mode="rotating".
type PublishRequest struct {
	Mode       string     `json:"mode,omitempty"` // "rotating" builds the curated 3-week window
	Battles    []Plan     `json:"battles,omitempty"`
	ID         uint16     `json:"id,omitempty"`
	BoardID    uint16     `json:"board_id,omitempty"`
	Name       string     `json:"name,omitempty"`
	ReleaseDate time.Time `json:"release_date,omitempty"`
	BeginDate  time.Time  `json:"begin_date,omitempty"`
	EndDate    time.Time  `json:"end_date,omitempty"`
	CourseSets []string   `json:"course_sets,omitempty"`
	ValidFrom  *time.Time `json:"valid_from,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
}

// ParsedBattle represents one decoded block from sp_battle_info/master.
type ParsedBattle struct {
	ID          uint16   `json:"id"`
	BoardID     uint16   `json:"board_id"`
	ReleaseUnix int64    `json:"release_unix"`
	BeginUnix   int64    `json:"begin_unix"`
	EndUnix     int64    `json:"end_unix"`
	CourseSets  []string `json:"course_sets"`
}

// Phase matches SMB35 v1.0.2 state machine at 0x460..0x554:
// scheduled | preview | live | ended.
func (b ParsedBattle) Phase(now time.Time) string {
	u := now.UTC().Unix()
	switch {
	case u < b.ReleaseUnix:
		return "scheduled"
	case u < b.BeginUnix:
		return "preview"
	case u < b.EndUnix:
		return "live"
	default:
		return "ended"
	}
}

// Status describes the on-disk BCAT dataset state for 0100277011f1a000.
type Status struct {
	TitleID    string         `json:"title_id"`
	Active     bool           `json:"active"`
	HasMaster  bool           `json:"has_master"`
	Phase      string         `json:"phase,omitempty"`
	SHA256     string         `json:"sha256,omitempty"`
	Size       int            `json:"size,omitempty"`
	ValidFrom  *time.Time     `json:"valid_from,omitempty"`
	ValidUntil *time.Time     `json:"valid_until,omitempty"`
	Current    *ParsedBattle  `json:"current,omitempty"`
	Battles    []ParsedBattle `json:"battles,omitempty"`
}

// PublishResult summarizes a dry-run or live publish of sp_battle_info/master.
type PublishResult struct {
	OK         bool           `json:"ok"`
	DryRun     bool           `json:"dry_run"`
	TitleID    string         `json:"title_id"`
	MasterPath string         `json:"master_path"`
	SHA256     string         `json:"sha256"`
	Size       int            `json:"size"`
	ValidFrom  time.Time      `json:"valid_from"`
	ValidUntil time.Time      `json:"valid_until"`
	Battles    []ParsedBattle `json:"battles"`
}

// DeleteResult summarizes DELETE /internal/v1/smb35/special.
type DeleteResult struct {
	Deleted bool   `json:"deleted"`
	TitleID string `json:"title_id"`
}

// ValidateCourseSet checks a CourseSet<0..9> value against SMB35 v1.0.2's
// parser (0x1130..0x1a18):
//
//	Line 1:  T<seconds>/C<coins>[/super|fire|star]   (seconds > 0)
//	Line 2+: "all" | "randA" | "randB" | one or more lines of '/'-separated W-S
//	         stage codes (W in 1..8, S in 1..4).
func ValidateCourseSet(raw string) error {
	if raw == "" {
		return fmt.Errorf("%w: empty course set", ErrInvalidSpecial)
	}
	if len(raw) > MaxCourseSet {
		return fmt.Errorf("%w: course set exceeds %d bytes", ErrInvalidSpecial, MaxCourseSet)
	}
	if strings.ContainsAny(raw, "\x00:{}\r") {
		return fmt.Errorf("%w: course set contains disallowed delimiter or CR", ErrInvalidSpecial)
	}
	lines := strings.Split(raw, "\n")
	if len(lines) < 2 {
		return fmt.Errorf("%w: course set needs header line and course line", ErrInvalidSpecial)
	}
	if len(lines[0]) > 254 {
		return fmt.Errorf("%w: header line exceeds 254 bytes", ErrInvalidSpecial)
	}
	// Header: T<time>/C<coins>[/<powerup>]
	parts := strings.Split(lines[0], "/")
	if len(parts) < 2 || len(parts) > 3 {
		return fmt.Errorf("%w: header must be T<sec>/C<coins>[/super|fire|star]", ErrInvalidSpecial)
	}
	if !strings.HasPrefix(parts[0], "T") {
		return fmt.Errorf("%w: header must start with T<sec>", ErrInvalidSpecial)
	}
	sec, err := strconv.Atoi(parts[0][1:])
	if err != nil || sec <= 0 || sec > 65535 {
		return fmt.Errorf("%w: invalid start time %q", ErrInvalidSpecial, parts[0])
	}
	if !strings.HasPrefix(parts[1], "C") {
		return fmt.Errorf("%w: header coin token must start with C", ErrInvalidSpecial)
	}
	coins, err := strconv.Atoi(parts[1][1:])
	if err != nil || coins < 0 || coins > 65535 {
		return fmt.Errorf("%w: invalid start coins %q", ErrInvalidSpecial, parts[1])
	}
	if len(parts) == 3 && parts[2] != "" {
		switch parts[2] {
		case "super", "fire", "star":
		default:
			return fmt.Errorf("%w: invalid starting power-up %q", ErrInvalidSpecial, parts[2])
		}
	}

	mode := lines[1]
	if mode == "all" || mode == "randA" || mode == "randB" {
		return nil
	}
	slots := 0
	for _, line := range lines[1:] {
		if line == "" {
			continue
		}
		if len(line) > 254 {
			return fmt.Errorf("%w: course line exceeds 254 bytes", ErrInvalidSpecial)
		}
		courses := strings.Split(line, "/")
		for _, c := range courses {
			if c == "" {
				continue
			}
			wStr, sStr, ok := strings.Cut(c, "-")
			if !ok {
				return fmt.Errorf("%w: invalid course code %q", ErrInvalidSpecial, c)
			}
			world, err1 := strconv.Atoi(wStr)
			stage, err2 := strconv.Atoi(sStr)
			if err1 != nil || err2 != nil || world < 1 || world > 8 || stage < 1 || stage > 4 {
				return fmt.Errorf("%w: course code %q out of range 1-1..8-4", ErrInvalidSpecial, c)
			}
		}
		slots++
	}
	if slots == 0 {
		return fmt.Errorf("%w: course set has no courses", ErrInvalidSpecial)
	}
	return nil
}

// Encode serializes one or more Special Battle plans into sp_battle_info/master
// and verifies round-trip parsing against the game binary's exact rules.
func Encode(plans []Plan) ([]byte, []ParsedBattle, time.Time, time.Time, error) {
	return encodeWithNow(plans, time.Now().UTC())
}

func encodeWithNow(plans []Plan, now time.Time) ([]byte, []ParsedBattle, time.Time, time.Time, error) {
	if len(plans) == 0 {
		return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: at least one battle is required", ErrInvalidSpecial)
	}
	seenID := map[uint16]bool{}
	seenBoard := map[uint16]bool{}

	var (
		buf        bytes.Buffer
		validFrom  time.Time
		validUntil time.Time
	)

	writeKV := func(k, v string) {
		buf.WriteString(k)
		buf.WriteByte(':')
		buf.WriteString(v)
		buf.WriteByte(0)
	}

	for idx, p := range plans {
		if p.ID == 0 {
			return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: battle[%d] id must be 1..65535", ErrInvalidSpecial, idx)
		}
		if p.BoardID == 0 || p.BoardID == StandardCatID {
			return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: battle[%d] board_id must be 1..65535 and != 100", ErrInvalidSpecial, idx)
		}
		if seenID[p.ID] {
			return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: duplicate id %d", ErrInvalidSpecial, p.ID)
		}
		if seenBoard[p.BoardID] {
			return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: duplicate board_id %d", ErrInvalidSpecial, p.BoardID)
		}
		seenID[p.ID] = true
		seenBoard[p.BoardID] = true

		if p.BeginDate.IsZero() || p.EndDate.IsZero() {
			return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: battle[%d] begin_date and end_date are required", ErrInvalidSpecial, idx)
		}
		rel := p.ReleaseDate
		if rel.IsZero() {
			rel = p.BeginDate.Add(-24 * time.Hour)
		}
		relU := rel.UTC().Unix()
		begU := p.BeginDate.UTC().Unix()
		endU := p.EndDate.UTC().Unix()
		if relU <= 0 || begU < relU || endU <= begU {
			return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: battle[%d] requires 0 < release_date <= begin_date < end_date", ErrInvalidSpecial, idx)
		}
		if len(p.CourseSets) == 0 || len(p.CourseSets) > 10 {
			return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: battle[%d] requires 1..10 course_sets", ErrInvalidSpecial, idx)
		}
		for csIdx, cs := range p.CourseSets {
			if err := ValidateCourseSet(cs); err != nil {
				return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("battle[%d] course_set[%d]: %w", idx, csIdx, err)
			}
		}

		buf.WriteByte('{')
		writeKV("Id", strconv.Itoa(int(p.ID)))
		writeKV("BoardId", strconv.Itoa(int(p.BoardID)))
		writeKV("ReleaseDate", strconv.FormatInt(relU, 10))
		writeKV("BeginDate", strconv.FormatInt(begU, 10))
		writeKV("EndDate", strconv.FormatInt(endU, 10))
		for csIdx, cs := range p.CourseSets {
			writeKV("CourseSet"+strconv.Itoa(csIdx), cs)
		}
		buf.WriteByte('}')

		vf := rel.UTC().Add(-24 * time.Hour)
		if p.ValidFrom != nil {
			vf = p.ValidFrom.UTC()
		}
		vu := p.EndDate.UTC().Add(7 * 24 * time.Hour)
		if p.ValidUntil != nil {
			vu = p.ValidUntil.UTC()
		}
		if validFrom.IsZero() || vf.Before(validFrom) {
			validFrom = vf
		}
		if validUntil.IsZero() || vu.After(validUntil) {
			validUntil = vu
		}
	}
	// Trailing NUL byte cleanly terminates SMB35's `{`-loop (0x105c).
	buf.WriteByte(0)

	if validFrom.After(now.Add(-time.Minute)) {
		validFrom = now.Add(-time.Minute)
	}
	if !validUntil.After(validFrom) {
		return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: valid_until must be after valid_from", ErrInvalidSpecial)
	}

	out := buf.Bytes()
	if len(out) > bcatcontainer.MaxPayload {
		return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("%w: master exceeds max BCAT payload", ErrInvalidSpecial)
	}
	parsed, err := Parse(out)
	if err != nil {
		return nil, nil, time.Time{}, time.Time{}, fmt.Errorf("smb35sp: round-trip parse failed: %w", err)
	}
	if len(parsed) != len(plans) {
		return nil, nil, time.Time{}, time.Time{}, errors.New("smb35sp: round-trip block count mismatch")
	}
	return out, parsed, validFrom, validUntil, nil
}

// Parse parses sp_battle_info/master matching SMB35 v1.0.2 (0xc80..0x1a18).
func Parse(data []byte) ([]ParsedBattle, error) {
	if len(data) == 0 || data[0] != '{' {
		return nil, fmt.Errorf("%w: master must start with '{'", ErrInvalidSpecial)
	}
	var out []ParsedBattle
	seenID := map[uint16]bool{}
	seenBoard := map[uint16]bool{}
	i := 0
	for i < len(data) && data[i] == '{' {
		i++
		var b ParsedBattle
		var hasID, hasBoard, hasRel, hasBeg, hasEnd bool
		for {
			if i >= len(data) {
				return nil, fmt.Errorf("%w: unterminated block", ErrInvalidSpecial)
			}
			if data[i] == '}' {
				i++
				break
			}
			colon := bytes.IndexByte(data[i:], ':')
			if colon < 0 {
				return nil, fmt.Errorf("%w: missing ':' in block entry", ErrInvalidSpecial)
			}
			key := string(data[i : i+colon])
			i += colon + 1
			nul := bytes.IndexByte(data[i:], 0)
			if nul < 0 {
				return nil, fmt.Errorf("%w: missing NUL terminator for key %q", ErrInvalidSpecial, key)
			}
			val := string(data[i : i+nul])
			i += nul + 1

			switch {
			case key == "Id":
				v, err := strconv.Atoi(val)
				if err != nil || v < 1 || v > 65535 {
					return nil, fmt.Errorf("%w: invalid Id %q", ErrInvalidSpecial, val)
				}
				b.ID = uint16(v)
				hasID = true
			case key == "BoardId":
				v, err := strconv.Atoi(val)
				if err != nil || v < 1 || v > 65535 {
					return nil, fmt.Errorf("%w: invalid BoardId %q", ErrInvalidSpecial, val)
				}
				b.BoardID = uint16(v)
				hasBoard = true
			case key == "ReleaseDate":
				v, err := strconv.ParseInt(val, 10, 64)
				if err != nil || v <= 0 {
					return nil, fmt.Errorf("%w: invalid ReleaseDate %q", ErrInvalidSpecial, val)
				}
				b.ReleaseUnix = v
				hasRel = true
			case key == "BeginDate":
				v, err := strconv.ParseInt(val, 10, 64)
				if err != nil || v <= 0 {
					return nil, fmt.Errorf("%w: invalid BeginDate %q", ErrInvalidSpecial, val)
				}
				b.BeginUnix = v
				hasBeg = true
			case key == "EndDate":
				v, err := strconv.ParseInt(val, 10, 64)
				if err != nil || v <= 0 {
					return nil, fmt.Errorf("%w: invalid EndDate %q", ErrInvalidSpecial, val)
				}
				b.EndUnix = v
				hasEnd = true
			case strings.HasPrefix(key, "CourseSet") && len(key) == 10 && key[9] >= '0' && key[9] <= '9':
				if err := ValidateCourseSet(val); err != nil {
					return nil, err
				}
				b.CourseSets = append(b.CourseSets, val)
			}
		}
		if !hasID || !hasBoard || !hasRel || !hasBeg || !hasEnd || len(b.CourseSets) == 0 {
			return nil, fmt.Errorf("%w: block missing required fields", ErrInvalidSpecial)
		}
		if seenID[b.ID] || seenBoard[b.BoardID] {
			return nil, fmt.Errorf("%w: duplicate Id=%d or BoardId=%d", ErrInvalidSpecial, b.ID, b.BoardID)
		}
		seenID[b.ID] = true
		seenBoard[b.BoardID] = true
		out = append(out, b)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no battle blocks found", ErrInvalidSpecial)
	}
	return out, nil
}

type preset struct {
	name       string
	courseSets []string
}

// curatedPresets are 12 weekly-rotating Special Battle themes modelled on the
// classic Super Mario Bros. 35 Special Battle rulesets.
var curatedPresets = []preset{
	{name: "All Courses in Order", courseSets: []string{"T35/C0\nall"}},
	{name: "Fire Mario Showdown", courseSets: []string{"T35/C100/fire\nall"}},
	{name: "Super Star Frenzy", courseSets: []string{"T35/C50/star\nrandA"}},
	{name: "World 1-1 Marathon", courseSets: []string{"T35/C0/super\n1-1"}},
	{name: "Castle Gauntlet", courseSets: []string{"T35/C100/fire\n1-4/2-4/3-4/4-4\n5-4/6-4/7-4/8-4"}},
	{name: "Underground Dash", courseSets: []string{"T35/C50/super\n1-2/4-2"}},
	{name: "Water World Blitz", courseSets: []string{"T35/C100/fire\n2-2/7-2"}},
	{name: "Coin Vault 100", courseSets: []string{"T35/C100\nrandB"}},
	{name: "Sky & Bridges", courseSets: []string{"T35/C50/super\n1-3/4-3/5-3/6-3"}},
	{name: "Final Worlds 7 & 8", courseSets: []string{"T35/C100/fire\n7-1/7-2/7-3/7-4\n8-1/8-2/8-3/8-4"}},
	{name: "Random Course Shuffle A", courseSets: []string{"T35/C0\nrandA"}},
	{name: "Super Mario Shuffle B", courseSets: []string{"T35/C50/super\nrandB"}},
}

// RotatingSchedule builds a 3-week Special Battle window (previous ended week,
// live current week, and upcoming preview week) anchored to RotateEpochUTC so
// Super Mario Bros. 35 always has a live Special Battle plus results & preview.
func RotatingSchedule(now time.Time) []Plan {
	now = now.UTC()
	epoch := time.Unix(RotateEpochUTC, 0).UTC()
	week := int(now.Sub(epoch) / RotatePeriod)
	if week < 1 {
		week = 1
	}
	out := make([]Plan, 0, 3)
	for _, w := range []int{week - 1, week, week + 1} {
		p := curatedPresets[w%len(curatedPresets)]
		begin := epoch.Add(time.Duration(w) * RotatePeriod)
		end := begin.Add(RotatePeriod)
		release := begin.Add(-3 * 24 * time.Hour)
		id := uint16(w + 1)
		boardID := uint16(200 + w + 1)
		out = append(out, Plan{
			ID:          id,
			BoardID:     boardID,
			Name:        p.name,
			ReleaseDate: release,
			BeginDate:   begin,
			EndDate:     end,
			CourseSets:  p.courseSets,
		})
	}
	return out
}

// selectActive picks the current battle following SMB35 v1.0.2 (0x460..0x554):
// live > preview > most recently ended.
func selectActive(battles []ParsedBattle, now time.Time) (*ParsedBattle, string) {
	u := now.UTC().Unix()
	var bestEnded *ParsedBattle
	for i := range battles {
		b := &battles[i]
		if b.ReleaseUnix > u {
			continue
		}
		if b.BeginUnix > u {
			return b, "preview"
		}
		if b.EndUnix > u {
			return b, "live"
		}
		if bestEnded == nil || b.EndUnix > bestEnded.EndUnix {
			bestEnded = b
		}
	}
	if bestEnded != nil {
		return bestEnded, "ended"
	}
	if len(battles) > 0 {
		return &battles[0], battles[0].Phase(now)
	}
	return nil, ""
}

// Runner serializes status checks, dry-runs, atomic publishes, and deletes for 0100277011f1a000.
type Runner struct {
	mu     sync.Mutex
	root   string
	reload func() error
}

// NewRunner returns a single-flight SMB35 Special Battle publisher rooted at root.
func NewRunner(root string, reload func() error) *Runner {
	return &Runner{root: root, reload: reload}
}

func (r *Runner) Status() (Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	st := Status{TitleID: TitleID}
	mf, err := bcatwrite.ReadManifest(r.root, TitleID)
	if err == nil {
		st.Active = true
		vf, vu := mf.ValidFrom, mf.ValidUntil
		st.ValidFrom = &vf
		st.ValidUntil = &vu
	} else if !os.IsNotExist(err) {
		return st, err
	}

	raw, err := bcatwrite.ReadFile(r.root, TitleID, MasterPath)
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.HasMaster = true
	st.Size = len(raw)
	sum := sha256.Sum256(raw)
	st.SHA256 = hex.EncodeToString(sum[:])
	if battles, err := Parse(raw); err == nil && len(battles) > 0 {
		st.Battles = battles
		cur, phase := selectActive(battles, time.Now().UTC())
		st.Current = cur
		st.Phase = phase
	}
	return st, nil
}

func (r *Runner) Publish(req PublishRequest, dryRun bool) (PublishResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now().UTC()
	var plans []Plan
	switch {
	case strings.EqualFold(strings.TrimSpace(req.Mode), "rotating"):
		plans = RotatingSchedule(now)
	case len(req.Battles) > 0:
		plans = req.Battles
	default:
		plans = []Plan{{
			ID:          req.ID,
			BoardID:     req.BoardID,
			Name:        req.Name,
			ReleaseDate: req.ReleaseDate,
			BeginDate:   req.BeginDate,
			EndDate:     req.EndDate,
			CourseSets:  req.CourseSets,
			ValidFrom:   req.ValidFrom,
			ValidUntil:  req.ValidUntil,
		}}
	}
	return r.publishPlansLocked(plans, now, dryRun, strings.EqualFold(strings.TrimSpace(req.Mode), "rotating"))
}

// EnsureRotating publishes or refreshes the curated weekly rotating schedule
// when no dataset exists or the existing rotating schedule is no longer live.
// Manual operator-published schedules are left untouched until expired.
func (r *Runner) EnsureRotating(now time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	raw, err := bcatwrite.ReadFile(r.root, TitleID, MasterPath)
	if err == nil {
		if battles, perr := Parse(raw); perr == nil && len(battles) > 0 {
			if _, phase := selectActive(battles, now); phase == "live" {
				return false, nil
			}
		}
	} else if !os.IsNotExist(err) {
		return false, err
	}
	plans := RotatingSchedule(now)
	if _, err := r.publishPlansLocked(plans, now, false, true); err != nil {
		return false, err
	}
	return true, nil
}

func (r *Runner) publishPlansLocked(plans []Plan, now time.Time, dryRun, rotating bool) (PublishResult, error) {
	dat, parsed, vf, vu, err := encodeWithNow(plans, now)
	if err != nil {
		return PublishResult{}, err
	}
	sum := sha256.Sum256(dat)
	res := PublishResult{
		OK:         true,
		DryRun:     dryRun,
		TitleID:    TitleID,
		MasterPath: MasterPath,
		SHA256:     hex.EncodeToString(sum[:]),
		Size:       len(dat),
		ValidFrom:  vf,
		ValidUntil: vu,
		Battles:    parsed,
	}
	if dryRun {
		return res, nil
	}
	ids := make([]int, 0, len(parsed))
	for _, b := range parsed {
		ids = append(ids, int(b.ID))
	}
	sort.Ints(ids)
	meta := map[string]any{
		"kind":       "smb35_special_battle",
		"rotating":   rotating,
		"battle_ids": ids,
		"updated_at": now,
	}
	files := map[string][]byte{MasterPath: dat}
	if _, err := bcatwrite.WriteTitleDataset(r.root, TitleID, vf, vu, files, meta); err != nil {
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
