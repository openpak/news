// SPDX-License-Identifier: AGPL-3.0-only

// Package bcatwrite provides atomic disk helpers for managing emulator BCAT
// title datasets compatible with internal/datasetfiles.
package bcatwrite

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/openpak/news/internal/bcatcontainer"
	"github.com/openpak/news/internal/content"
)

var relPathRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,31}/[A-Za-z0-9_.-]{1,31}$`)

// FileEntry matches one entry in manifest.json.
type FileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url,omitempty"`
}

// Manifest mirrors datasetfiles's manifest.json schema.
type Manifest struct {
	Format     int         `json:"format"`
	TitleID    string      `json:"title_id"`
	ValidFrom  time.Time   `json:"valid_from"`
	ValidUntil time.Time   `json:"valid_until"`
	Files      []FileEntry `json:"files"`
}

// ValidateTitleID verifies a 16-hex lowercase Switch title ID.
func ValidateTitleID(id string) error {
	return content.ValidateSwitchTitleID(strings.TrimSpace(strings.ToLower(id)))
}

// ValidateRelPath verifies a <dir>/<file> BCAT relative path matching datasetfiles.Load.
func ValidateRelPath(rel string) (dir, file string, err error) {
	if !relPathRe.MatchString(rel) || content.ValidateFilePath(rel) != nil {
		return "", "", fmt.Errorf("bcatwrite: invalid BCAT relative path %q", rel)
	}
	parts := strings.SplitN(rel, "/", 2)
	return parts[0], parts[1], nil
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ReadManifest reads and decodes <root>/<titleID>/manifest.json.
func ReadManifest(root, titleID string) (*Manifest, error) {
	if err := ValidateTitleID(titleID); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(root, titleID, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("bcatwrite: parse %s manifest: %w", titleID, err)
	}
	return &m, nil
}

// ReadFile reads one regular file at <root>/<titleID>/files/<relPath>.
func ReadFile(root, titleID, relPath string) ([]byte, error) {
	if err := ValidateTitleID(titleID); err != nil {
		return nil, err
	}
	if _, _, err := ValidateRelPath(relPath); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(root, titleID, "files", filepath.FromSlash(relPath)))
}

// ReadMeta reads optional <root>/<titleID>/meta.json into dst.
// Returns (false, nil) when meta.json does not exist.
func ReadMeta(root, titleID string, dst any) (bool, error) {
	if err := ValidateTitleID(titleID); err != nil {
		return false, err
	}
	b, err := os.ReadFile(filepath.Join(root, titleID, "meta.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return false, err
	}
	return true, nil
}

// ReadDirFiles loads existing regular files inside <root>/<titleID>/files/<dir>/
// for each listed directory, keyed as "<dir>/<file>". Missing directories are ignored.
func ReadDirFiles(root, titleID string, dirs ...string) (map[string][]byte, error) {
	if err := ValidateTitleID(titleID); err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, dir := range dirs {
		if dir == "" || strings.Contains(dir, "/") || strings.Contains(dir, "..") {
			return nil, fmt.Errorf("bcatwrite: invalid dir %q", dir)
		}
		fullDir := filepath.Join(root, titleID, "files", dir)
		ents, err := os.ReadDir(fullDir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, ent := range ents {
			if !ent.Type().IsRegular() {
				continue
			}
			rel := dir + "/" + ent.Name()
			if _, _, err := ValidateRelPath(rel); err != nil {
				return nil, err
			}
			b, err := os.ReadFile(filepath.Join(fullDir, ent.Name()))
			if err != nil {
				return nil, err
			}
			if len(b) == 0 || len(b) > bcatcontainer.MaxPayload {
				return nil, fmt.Errorf("bcatwrite: preserved file %q size %d out of range", rel, len(b))
			}
			out[rel] = b
		}
	}
	return out, nil
}

// WriteTitleDataset writes all payload files, optional meta.json, and manifest.json
// atomically under <root>/<titleID> without leaving non-title staging dirs in root.
func WriteTitleDataset(root, titleID string, validFrom, validUntil time.Time, files map[string][]byte, meta any) ([]FileEntry, error) {
	if err := ValidateTitleID(titleID); err != nil {
		return nil, err
	}
	if validFrom.IsZero() || validUntil.IsZero() || !validUntil.After(validFrom) {
		return nil, errors.New("bcatwrite: valid_until must be after valid_from")
	}
	if len(files) == 0 {
		return nil, errors.New("bcatwrite: at least one file is required")
	}

	paths := make([]string, 0, len(files))
	for p, data := range files {
		if _, _, err := ValidateRelPath(p); err != nil {
			return nil, err
		}
		if len(data) == 0 || len(data) > bcatcontainer.MaxPayload {
			return nil, fmt.Errorf("bcatwrite: file %q size %d must be 1..%d", p, len(data), bcatcontainer.MaxPayload)
		}
		paths = append(paths, p)
	}
	sort.Strings(paths)

	titleDir := filepath.Join(root, titleID)
	_, statErr := os.Stat(titleDir)
	existed := statErr == nil
	if err := os.MkdirAll(filepath.Join(titleDir, "files"), 0o755); err != nil {
		return nil, err
	}
	rollback := !existed
	defer func() {
		if rollback {
			_ = os.RemoveAll(titleDir)
		}
	}()

	entries := make([]FileEntry, 0, len(paths))
	wantSet := make(map[string]bool, len(paths))
	for _, rel := range paths {
		data := files[rel]
		wantSet[rel] = true
		dst := filepath.Join(titleDir, "files", filepath.FromSlash(rel))
		if err := writeAtomic(dst, data); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		entries = append(entries, FileEntry{
			Path:   rel,
			Size:   int64(len(data)),
			SHA256: hex.EncodeToString(sum[:]),
			URL:    "/api/emulator/v1/bcat/titles/" + titleID + "/files/" + rel,
		})
	}

	// Remove files from files/ that are no longer part of this dataset revision.
	filesRoot := filepath.Join(titleDir, "files")
	_ = filepath.WalkDir(filesRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		relFS, err := filepath.Rel(filesRoot, p)
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(relFS)
		if !wantSet[rel] {
			_ = os.Remove(p)
		}
		return nil
	})
	if dirEnts, err := os.ReadDir(filesRoot); err == nil {
		for _, ent := range dirEnts {
			if ent.IsDir() {
				sub := filepath.Join(filesRoot, ent.Name())
				if subEnts, err := os.ReadDir(sub); err == nil && len(subEnts) == 0 {
					_ = os.Remove(sub)
				}
			}
		}
	}

	if meta != nil {
		mb, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := writeAtomic(filepath.Join(titleDir, "meta.json"), append(mb, '\n')); err != nil {
			return nil, err
		}
	}

	mf := Manifest{
		Format:     1,
		TitleID:    titleID,
		ValidFrom:  validFrom.UTC(),
		ValidUntil: validUntil.UTC(),
		Files:      entries,
	}
	mb, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(titleDir, "manifest.json"), append(mb, '\n')); err != nil {
		return nil, err
	}
	rollback = false
	return entries, nil
}

// RemoveTitleDataset deletes <root>/<titleID> if present.
func RemoveTitleDataset(root, titleID string) (bool, error) {
	if err := ValidateTitleID(titleID); err != nil {
		return false, err
	}
	titleDir := filepath.Join(root, titleID)
	if _, err := os.Stat(titleDir); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := os.RemoveAll(titleDir); err != nil {
		return false, err
	}
	return true, nil
}
