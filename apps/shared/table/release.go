package table

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const (
	aliasExcelFileName     = "别名.xlsx"
	digestFieldSep         = "\x00"
	defaultShortVersionLen = 12
)

// ShortVersionFromSHA derives a compact version label from a hex SHA-256 digest.
func ShortVersionFromSHA(shaHex string) string {
	s := strings.TrimSpace(shaHex)
	if len(s) <= defaultShortVersionLen {
		return s
	}
	return s[:defaultShortVersionLen]
}

var (
	ErrTableDigestMismatch = errors.New("table: directory SHA-256 digest mismatch")
)

// TableReleaseMeta records the active configuration table snapshot version and SHA-256 digest.
type TableReleaseMeta struct {
	Version      string `json:"version"`
	SHA256       string `json:"sha256"`
	Dir          string `json:"dir"`
	FileCount    int    `json:"fileCount"`
	LoadedAtUnix int64  `json:"loadedAtUnix"`
}

var activeRelease atomic.Pointer[TableReleaseMeta]

// ActiveRelease returns the metadata of the currently active Table snapshot (nil before first reload).
func ActiveRelease() *TableReleaseMeta {
	r := activeRelease.Load()
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

// managedExcelFiles returns the sorted, deduplicated list of Excel filenames declared on Table (plus 别名.xlsx if present).
func managedExcelFiles(dir string) []string {
	t := reflect.TypeFor[Table]()
	seen := make(map[string]struct{}, t.NumField()+1)
	var names []string
	for i := range t.NumField() {
		spec := t.Field(i).Tag.Get(tagTableFile)
		if spec == "" {
			continue
		}
		fileName := strings.TrimSpace(strings.SplitN(spec, fileSheetSep, 2)[0])
		if fileName == "" {
			continue
		}
		if _, dup := seen[fileName]; !dup {
			seen[fileName] = struct{}{}
			names = append(names, fileName)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, aliasExcelFileName)); err == nil {
		if _, dup := seen[aliasExcelFileName]; !dup {
			seen[aliasExcelFileName] = struct{}{}
			names = append(names, aliasExcelFileName)
		}
	}
	sort.Strings(names)
	return names
}

// ComputeDirDigest computes a deterministic SHA-256 digest across all managed Excel files in dir.
func ComputeDirDigest(dir string) (sha256Hex string, fileCount int, err error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		cleanDir = defaultTableDir
	}
	files := managedExcelFiles(cleanDir)
	h := sha256.New()
	for _, name := range files {
		raw, rErr := os.ReadFile(filepath.Join(cleanDir, name))
		if rErr != nil {
			return "", 0, fmt.Errorf("read table file %q: %w", name, rErr)
		}
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte(digestFieldSep))
		_, _ = h.Write(raw)
		_, _ = h.Write([]byte(digestFieldSep))
		fileCount++
	}
	return hex.EncodeToString(h.Sum(nil)), fileCount, nil
}

// ReloadVerified verifies the directory's SHA-256 digest (when expectedSHA256 is non-empty),
// executes atomic Reload (preserving the previous snapshot on any parse or cross-table check failure),
// and publishes updated TableReleaseMeta.
func ReloadVerified(dir, version, expectedSHA256 string) (*TableReleaseMeta, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		cleanDir = defaultTableDir
	}
	actualSHA, fileCount, err := ComputeDirDigest(cleanDir)
	if err != nil {
		return nil, err
	}
	if exp := strings.TrimSpace(expectedSHA256); exp != "" && !strings.EqualFold(actualSHA, exp) {
		return nil, fmt.Errorf("%w: want=%s got=%s", ErrTableDigestMismatch, exp, actualSHA)
	}
	if err := Reload(cleanDir); err != nil {
		return nil, err
	}
	ver := strings.TrimSpace(version)
	if ver == "" {
		ver = ShortVersionFromSHA(actualSHA)
	}
	meta := &TableReleaseMeta{
		Version:      ver,
		SHA256:       actualSHA,
		Dir:          cleanDir,
		FileCount:    fileCount,
		LoadedAtUnix: time.Now().UTC().Unix(),
	}
	activeRelease.Store(meta)
	cp := *meta
	return &cp, nil
}
