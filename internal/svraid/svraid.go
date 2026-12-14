// SPDX-License-Identifier: AGPL-3.0-only

// Package svraid validates and publishes Pokémon Scarlet & Violet Poké Portal News
// (Tera Raid Battle event) BCAT datasets for 0100a3d008c5c000 and 01008f6008c5e000.
package svraid

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/openpak/news/internal/bcatcontainer"
	"github.com/openpak/news/internal/bcatwrite"
)

const (
	ScarletTitleID = "0100a3d008c5c000"
	VioletTitleID  = "01008f6008c5e000"
	DefaultDir     = "01"
)

var RequiredFiles = []string{
	"event_raid_identifier",
	"raid_enemy_array",
	"fixed_reward_item_array",
	"lottery_reward_item_array",
	"raid_priority_array",
}

var (
	// ErrInvalidRaid marks malformed SV Tera Raid pack or BCAT publish requests.
	ErrInvalidRaid = errors.New("svraid: invalid tera raid pack")

	packIDRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	segRe    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,31}$`)
)

// PublishRequest describes a dry-run or live Tera Raid BCAT dataset update.
type PublishRequest struct {
	Target     string            `json:"target,omitempty"` // scarlet | violet | both (default: both)
	EventID    string            `json:"event_id,omitempty"`
	Dir        string            `json:"dir,omitempty"`
	PackID     string            `json:"pack_id,omitempty"`
	Files      map[string]string `json:"files,omitempty"` // base64 bytes per file name
	ValidFrom  *time.Time        `json:"valid_from,omitempty"`
	ValidUntil *time.Time        `json:"valid_until,omitempty"`
}

// TargetStatus summarizes the active BCAT dataset for one SV version.
type TargetStatus struct {
	Target     string                `json:"target"`
	TitleID    string                `json:"title_id"`
	Active     bool                  `json:"active"`
	EventID    string                `json:"event_id,omitempty"`
	Identifier uint32                `json:"identifier,omitempty"`
	Dir        string                `json:"dir,omitempty"`
	PackID     string                `json:"pack_id,omitempty"`
	ValidFrom  *time.Time            `json:"valid_from,omitempty"`
	ValidUntil *time.Time            `json:"valid_until,omitempty"`
	UpdatedAt  *time.Time            `json:"updated_at,omitempty"`
	Files      []bcatwrite.FileEntry `json:"files,omitempty"`
}

// Status reports current BCAT state for both Scarlet and Violet.
type Status struct {
	PacksConfigured bool           `json:"packs_configured"`
	Targets         []TargetStatus `json:"targets"`
}

// PublishedTarget summarizes one version in a PublishResult.
type PublishedTarget struct {
	Target     string                `json:"target"`
	TitleID    string                `json:"title_id"`
	Identifier uint32                `json:"identifier,omitempty"`
	Files      []bcatwrite.FileEntry `json:"files"`
}

// PublishResult summarizes a dry-run or live SV Tera Raid BCAT publish.
type PublishResult struct {
	OK         bool              `json:"ok"`
	DryRun     bool              `json:"dry_run"`
	EventID    string            `json:"event_id,omitempty"`
	Dir        string            `json:"dir"`
	PackID     string            `json:"pack_id,omitempty"`
	ValidFrom  time.Time         `json:"valid_from"`
	ValidUntil time.Time         `json:"valid_until"`
	Targets    []PublishedTarget `json:"targets"`
}

// DeleteResult summarizes DELETE /internal/v1/sv/raid.
type DeleteResult struct {
	Deleted map[string]bool `json:"deleted"`
}

type raidMeta struct {
	Kind       string    `json:"kind"`
	EventID    string    `json:"event_id,omitempty"`
	Identifier uint32    `json:"identifier,omitempty"`
	Dir        string    `json:"dir"`
	PackID     string    `json:"pack_id,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type targetSpec struct {
	Name    string
	TitleID string
}

func resolveTargets(raw string) ([]targetSpec, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "both":
		return []targetSpec{
			{Name: "scarlet", TitleID: ScarletTitleID},
			{Name: "violet", TitleID: VioletTitleID},
		}, nil
	case "scarlet":
		return []targetSpec{{Name: "scarlet", TitleID: ScarletTitleID}}, nil
	case "violet":
		return []targetSpec{{Name: "violet", TitleID: VioletTitleID}}, nil
	default:
		return nil, fmt.Errorf("%w: unknown target %q (want scarlet, violet, or both)", ErrInvalidRaid, raw)
	}
}

// ValidateFlatBuffer verifies structural bounds of a FlatBuffer root offset, vtable, and table.
func ValidateFlatBuffer(name string, b []byte) error {
	if len(b) < 12 || len(b) > bcatcontainer.MaxPayload {
		return fmt.Errorf("%w: %s size %d invalid for FlatBuffer", ErrInvalidRaid, name, len(b))
	}
	rootOff := binary.LittleEndian.Uint32(b[0:4])
	if rootOff < 4 || int(rootOff) > len(b)-4 {
		return fmt.Errorf("%w: %s root offset %d out of range", ErrInvalidRaid, name, rootOff)
	}
	vtableRel := int32(binary.LittleEndian.Uint32(b[rootOff : rootOff+4]))
	vtablePos := int(rootOff) - int(vtableRel)
	if vtablePos < 0 || vtablePos > len(b)-4 {
		return fmt.Errorf("%w: %s vtable offset %d out of range", ErrInvalidRaid, name, vtablePos)
	}
	vtableSize := int(binary.LittleEndian.Uint16(b[vtablePos : vtablePos+2]))
	tableSize := int(binary.LittleEndian.Uint16(b[vtablePos+2 : vtablePos+4]))
	if vtableSize < 4 || vtablePos+vtableSize > len(b) {
		return fmt.Errorf("%w: %s vtable size %d out of range", ErrInvalidRaid, name, vtableSize)
	}
	if tableSize < 4 || int(rootOff)+tableSize > len(b) {
		return fmt.Errorf("%w: %s table size %d out of range", ErrInvalidRaid, name, tableSize)
	}
	return nil
}

func validateIdentifierBytes(b []byte) (uint32, error) {
	if len(b) == 4 {
		id := binary.LittleEndian.Uint32(b)
		if id == 0 {
			return 0, fmt.Errorf("%w: event_raid_identifier uint32 cannot be zero", ErrInvalidRaid)
		}
		return id, nil
	}
	if err := ValidateFlatBuffer("event_raid_identifier", b); err != nil {
		return 0, err
	}
	return 0, nil
}

func readRegularFromRoot(root *os.Root, rel string) ([]byte, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > bcatcontainer.MaxPayload {
		return nil, fmt.Errorf("%w: pack file %q must be regular and 1..%d bytes", ErrInvalidRaid, rel, bcatcontainer.MaxPayload)
	}
	data, err := io.ReadAll(io.LimitReader(f, bcatcontainer.MaxPayload+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > bcatcontainer.MaxPayload {
		return nil, fmt.Errorf("%w: pack file %q exceeds max payload", ErrInvalidRaid, rel)
	}
	return data, nil
}

func loadPackFiles(packsDir, packID, targetName string) (map[string][]byte, error) {
	if strings.TrimSpace(packsDir) == "" {
		return nil, fmt.Errorf("%w: pack_id requested but BCAT_SV_PACKS_DIR is unset", ErrInvalidRaid)
	}
	if !packIDRe.MatchString(packID) || strings.Contains(packID, "..") {
		return nil, fmt.Errorf("%w: invalid pack_id %q", ErrInvalidRaid, packID)
	}
	baseRoot, err := os.OpenRoot(packsDir)
	if err != nil {
		return nil, fmt.Errorf("%w: open packs dir: %v", ErrInvalidRaid, err)
	}
	defer baseRoot.Close()

	packRoot, err := baseRoot.OpenRoot(packID)
	if err != nil {
		return nil, fmt.Errorf("%w: pack %q not found: %v", ErrInvalidRaid, packID, err)
	}
	defer packRoot.Close()

	loadSub := func(r *os.Root) (map[string][]byte, error) {
		dir, err := r.Open(".")
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		ents, err := dir.ReadDir(-1)
		if err != nil {
			return nil, err
		}
		out := map[string][]byte{}
		for _, ent := range ents {
			if ent.IsDir() || !ent.Type().IsRegular() {
				continue
			}
			name := ent.Name()
			if !segRe.MatchString(name) {
				return nil, fmt.Errorf("%w: invalid filename %q in pack", ErrInvalidRaid, name)
			}
			b, err := readRegularFromRoot(r, name)
			if err != nil {
				return nil, err
			}
			out[name] = b
		}
		return out, nil
	}

	if subRoot, err := packRoot.OpenRoot(targetName); err == nil {
		defer subRoot.Close()
		return loadSub(subRoot)
	}
	return loadSub(packRoot)
}

func decodeInlineFiles(files map[string]string) (map[string][]byte, error) {
	out := make(map[string][]byte, len(files))
	for name, b64 := range files {
		clean := strings.TrimSpace(name)
		if !segRe.MatchString(clean) {
			return nil, fmt.Errorf("%w: invalid file name %q", ErrInvalidRaid, name)
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, fmt.Errorf("%w: decode base64 %q: %v", ErrInvalidRaid, name, err)
		}
		out[clean] = raw
	}
	return out, nil
}

func validateAndPrefixFiles(dir string, raw map[string][]byte) (map[string][]byte, uint32, error) {
	if !segRe.MatchString(dir) {
		return nil, 0, fmt.Errorf("%w: invalid BCAT dir %q", ErrInvalidRaid, dir)
	}
	for _, reqName := range RequiredFiles {
		if _, ok := raw[reqName]; !ok {
			return nil, 0, fmt.Errorf("%w: missing required file %q", ErrInvalidRaid, reqName)
		}
	}
	prefixed := make(map[string][]byte, len(raw))
	var id uint32
	for name, b := range raw {
		rel := dir + "/" + name
		if _, _, err := bcatwrite.ValidateRelPath(rel); err != nil {
			return nil, 0, fmt.Errorf("%w: %v", ErrInvalidRaid, err)
		}
		if len(b) == 0 || len(b) > bcatcontainer.MaxPayload {
			return nil, 0, fmt.Errorf("%w: file %q size %d out of range", ErrInvalidRaid, name, len(b))
		}
		if name == "event_raid_identifier" {
			var err error
			id, err = validateIdentifierBytes(b)
			if err != nil {
				return nil, 0, err
			}
		} else {
			if err := ValidateFlatBuffer(name, b); err != nil {
				return nil, 0, err
			}
		}
		prefixed[rel] = b
	}
	return prefixed, id, nil
}

// Runner serializes status, dry-run validation, atomic writes, and deletes for SV raids.
type Runner struct {
	mu       sync.Mutex
	root     string
	packsDir string
	reload   func() error
}

// NewRunner creates an SV Tera Raid BCAT runner.
func NewRunner(root, packsDir string, reload func() error) *Runner {
	return &Runner{root: root, packsDir: packsDir, reload: reload}
}

func (r *Runner) Status() (Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	specs := []targetSpec{
		{Name: "scarlet", TitleID: ScarletTitleID},
		{Name: "violet", TitleID: VioletTitleID},
	}
	out := Status{
		PacksConfigured: strings.TrimSpace(r.packsDir) != "",
		Targets:         make([]TargetStatus, 0, len(specs)),
	}
	for _, sp := range specs {
		ts := TargetStatus{Target: sp.Name, TitleID: sp.TitleID}
		mf, err := bcatwrite.ReadManifest(r.root, sp.TitleID)
		if err == nil {
			ts.Active = true
			vf, vu := mf.ValidFrom, mf.ValidUntil
			ts.ValidFrom = &vf
			ts.ValidUntil = &vu
			ts.Files = mf.Files
		} else if !os.IsNotExist(err) {
			return out, err
		}
		var meta raidMeta
		if ok, err := bcatwrite.ReadMeta(r.root, sp.TitleID, &meta); err == nil && ok {
			ts.EventID = meta.EventID
			ts.Identifier = meta.Identifier
			ts.Dir = meta.Dir
			ts.PackID = meta.PackID
			if !meta.UpdatedAt.IsZero() {
				ua := meta.UpdatedAt
				ts.UpdatedAt = &ua
			}
		}
		out.Targets = append(out.Targets, ts)
	}
	return out, nil
}

func summarizeEntries(titleID string, files map[string][]byte) []bcatwrite.FileEntry {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]bcatwrite.FileEntry, 0, len(paths))
	for _, rel := range paths {
		b := files[rel]
		sum := sha256.Sum256(b)
		out = append(out, bcatwrite.FileEntry{
			Path:   rel,
			Size:   int64(len(b)),
			SHA256: hex.EncodeToString(sum[:]),
			URL:    "/api/emulator/v1/bcat/titles/" + titleID + "/files/" + rel,
		})
	}
	return out
}

func (r *Runner) Publish(req PublishRequest, dryRun bool) (PublishResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	targets, err := resolveTargets(req.Target)
	if err != nil {
		return PublishResult{}, err
	}
	hasPack := strings.TrimSpace(req.PackID) != ""
	hasFiles := len(req.Files) > 0
	if hasPack == hasFiles {
		return PublishResult{}, fmt.Errorf("%w: provide exactly one of pack_id or files", ErrInvalidRaid)
	}
	dir := strings.TrimSpace(req.Dir)
	if dir == "" {
		dir = DefaultDir
	}
	now := time.Now().UTC()
	vf := now.Add(-time.Minute)
	if req.ValidFrom != nil && !req.ValidFrom.IsZero() {
		vf = req.ValidFrom.UTC()
	}
	vu := now.Add(14 * 24 * time.Hour)
	if req.ValidUntil != nil && !req.ValidUntil.IsZero() {
		vu = req.ValidUntil.UTC()
	}
	if !vu.After(vf) {
		return PublishResult{}, fmt.Errorf("%w: valid_until must be after valid_from", ErrInvalidRaid)
	}

	type prepared struct {
		spec    targetSpec
		files   map[string][]byte
		id      uint32
		entries []bcatwrite.FileEntry
	}
	var inlineDecoded map[string][]byte
	if hasFiles {
		inlineDecoded, err = decodeInlineFiles(req.Files)
		if err != nil {
			return PublishResult{}, err
		}
	}

	prepList := make([]prepared, 0, len(targets))
	for _, sp := range targets {
		raw := inlineDecoded
		if hasPack {
			raw, err = loadPackFiles(r.packsDir, req.PackID, sp.Name)
			if err != nil {
				return PublishResult{}, err
			}
		}
		prefixed, id, err := validateAndPrefixFiles(dir, raw)
		if err != nil {
			return PublishResult{}, err
		}
		prepList = append(prepList, prepared{
			spec:    sp,
			files:   prefixed,
			id:      id,
			entries: summarizeEntries(sp.TitleID, prefixed),
		})
	}

	res := PublishResult{
		OK:         true,
		DryRun:     dryRun,
		EventID:    strings.TrimSpace(req.EventID),
		Dir:        dir,
		PackID:     strings.TrimSpace(req.PackID),
		ValidFrom:  vf,
		ValidUntil: vu,
		Targets:    make([]PublishedTarget, 0, len(prepList)),
	}
	for _, p := range prepList {
		res.Targets = append(res.Targets, PublishedTarget{
			Target:     p.spec.Name,
			TitleID:    p.spec.TitleID,
			Identifier: p.id,
			Files:      p.entries,
		})
	}
	if dryRun {
		return res, nil
	}

	for _, p := range prepList {
		meta := raidMeta{
			Kind:       "sv_tera_raid",
			EventID:    res.EventID,
			Identifier: p.id,
			Dir:        dir,
			PackID:     res.PackID,
			UpdatedAt:  now,
		}
		if _, err := bcatwrite.WriteTitleDataset(r.root, p.spec.TitleID, vf, vu, p.files, meta); err != nil {
			return PublishResult{}, err
		}
	}
	if r.reload != nil {
		if err := r.reload(); err != nil {
			return PublishResult{}, err
		}
	}
	return res, nil
}

func (r *Runner) Delete(target string) (DeleteResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	targets, err := resolveTargets(target)
	if err != nil {
		return DeleteResult{}, err
	}
	deleted := map[string]bool{}
	any := false
	for _, sp := range targets {
		rm, err := bcatwrite.RemoveTitleDataset(r.root, sp.TitleID)
		if err != nil {
			return DeleteResult{}, err
		}
		deleted[sp.Name] = rm
		if rm {
			any = true
		}
	}
	if any && r.reload != nil {
		if err := r.reload(); err != nil {
			return DeleteResult{}, err
		}
	}
	return DeleteResult{Deleted: deleted}, nil
}

// PacksDirFromEnv returns filepath.Clean(BCAT_SV_PACKS_DIR) when set.
func PacksDirFromEnv() string {
	v := strings.TrimSpace(os.Getenv("BCAT_SV_PACKS_DIR"))
	if v == "" {
		return ""
	}
	return filepath.Clean(v)
}
