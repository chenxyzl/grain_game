package table

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
)

const (
	defaultTableDir = "table"
	tagTableFile    = "file"
	fileSheetSep    = ";"
)

var table atomic.Pointer[Table] // 只读配置表原子快照，支持无锁并发读取与不停服热更

// Reload loads all Excel tables from dir, executes per-table afterLoad hooks,
// runs cross-table integrity checks, and atomically publishes the new Table snapshot.
// If any file fails to load or validate, the previously active snapshot remains untouched.
func Reload(dir string) error {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		cleanDir = defaultTableDir
	}
	v := &Table{}
	m := reflect.ValueOf(v).Elem()

	var loaded []struct {
		name   string
		loader iLoader
	}
	var finals []struct {
		name   string
		loader finalLoader
	}

	// Phase 1: load all Excel-backed iLoader tables.
	for i := 0; i < m.NumField(); i++ {
		fieldSpec := m.Type().Field(i)
		spec := fieldSpec.Tag.Get(tagTableFile)
		if spec == "" {
			continue
		}
		cv := reflect.New(m.Field(i).Type().Elem())
		m.Field(i).Set(cv)
		ldr, ok := cv.Interface().(iLoader)
		if !ok {
			return fmt.Errorf("table %s (%s) does not implement iLoader", fieldSpec.Name, spec)
		}
		fullSpec := joinTableSpec(cleanDir, spec)
		if err := ldr.load(fullSpec); err != nil {
			return fmt.Errorf("table %s (%s) load failed: %w", fieldSpec.Name, spec, err)
		}
		if err := ldr.afterLoad(); err != nil {
			return fmt.Errorf("table %s (%s) afterLoad failed: %w", fieldSpec.Name, spec, err)
		}
		loaded = append(loaded, struct {
			name   string
			loader iLoader
		}{name: fieldSpec.Name, loader: ldr})
	}

	// Phase 2: load any derived finalLoader tables.
	for i := 0; i < m.NumField(); i++ {
		fieldSpec := m.Type().Field(i)
		if fieldSpec.Tag.Get(tagTableFile) != "" {
			continue
		}
		cv := reflect.New(m.Field(i).Type().Elem())
		m.Field(i).Set(cv)
		ldr, ok := cv.Interface().(finalLoader)
		if !ok {
			return fmt.Errorf("table %s does not implement finalLoader", fieldSpec.Name)
		}
		if err := ldr.load(v); err != nil {
			return fmt.Errorf("final table %s load failed: %w", fieldSpec.Name, err)
		}
		if err := ldr.afterLoad(); err != nil {
			return fmt.Errorf("final table %s afterLoad failed: %w", fieldSpec.Name, err)
		}
		finals = append(finals, struct {
			name   string
			loader finalLoader
		}{name: fieldSpec.Name, loader: ldr})
	}

	// Phase 3: cross-table integrity validation (Fail-Fast before publishing).
	for _, entry := range loaded {
		if err := entry.loader.check(v); err != nil {
			return fmt.Errorf("table %s check failed: %w", entry.name, err)
		}
	}
	for _, entry := range finals {
		if err := entry.loader.check(v); err != nil {
			return fmt.Errorf("final table %s check failed: %w", entry.name, err)
		}
	}

	table.Store(v)
	return nil
}

func joinTableSpec(dir, spec string) string {
	parts := strings.SplitN(spec, fileSheetSep, 2)
	fullPath := filepath.Join(dir, parts[0])
	if len(parts) == 2 {
		return fullPath + fileSheetSep + parts[1]
	}
	return fullPath
}

// Get returns the active read-only configuration table snapshot (nil if Reload has not been called).
func Get() *Table {
	return table.Load()
}

// ResetForTest clears the active global table snapshot.
func ResetForTest() {
	table.Store(nil)
	activeRelease.Store(nil)
}
