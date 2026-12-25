package table

import (
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

const (
	subSheetSep      = "-"
	nestTag          = "+"
	aliasTag         = "="
	defaultSheetName = "Sheet1"
	idColumnName     = "id"
	tagJSON          = "json"
	tagIgnore        = "-"
	excelExt         = ".xlsx"
	typePrefixAList  = "AList"
	typePrefixAMap   = "AMap"

	rowHeaderNames   = 0
	rowHeaderDefault = 2
	rowHeaderLink    = 3
	headerRows       = 6
)

type colMeta struct {
	jsonName  string
	colIdx    int
	fieldType reflect.Type
}

type rowLoader[K comparable, T any] struct {
	list []T
	data map[K]T

	fileFs         *excelize.File
	excelName      string
	sheetName      string
	cols           []colMeta
	colByTag       map[string]colMeta
	colDefaultVals map[int]string
	colAliasMap    map[int]map[string]string
	colLinkTable   map[int]map[string]string
}

// load parses the primary sheet and any matching split sheets ("<sheet>-*") from an Excel workbook.
func (l *rowLoader[K, T]) load(file string) error {
	l.excelName = file
	l.sheetName = defaultSheetName
	if parts := strings.SplitN(file, fileSheetSep, 2); len(parts) == 2 {
		l.excelName = parts[0]
		l.sheetName = parts[1]
	}
	l.list = nil
	l.data = make(map[K]T)

	f, err := excelize.OpenFile(l.excelName)
	if err != nil {
		return fmt.Errorf("open excel %q: %w", l.excelName, err)
	}
	l.fileFs = f
	defer func() {
		l.fileFs = nil
		_ = f.Close()
	}()

	// Discover matching sheets: exact "<sheetName>" plus any split sheets "<sheetName>-*".
	sheets := l.matchSheets(f.GetSheetList())
	if len(sheets) == 0 {
		return fmt.Errorf("sheet %q not found in %q", l.sheetName, l.excelName)
	}
	for _, sheet := range sheets {
		if err := l.loadSheet(f, sheet); err != nil {
			return fmt.Errorf("sheet %q in %q: %w", sheet, l.excelName, err)
		}
	}
	return nil
}

func (l *rowLoader[K, T]) matchSheets(all []string) []string {
	prefix := l.sheetName + subSheetSep
	var matched []string
	for _, s := range all {
		if s == l.sheetName || strings.HasPrefix(s, prefix) {
			matched = append(matched, s)
		}
	}
	return matched
}

func (l *rowLoader[K, T]) loadSheet(f *excelize.File, sheet string) error {
	rows, err := f.GetRows(sheet)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	if err := l.parseHeader(rows[rowHeaderNames]); err != nil {
		return err
	}
	l.colDefaultVals = make(map[int]string)
	if len(rows) > rowHeaderDefault {
		l.parseDefault(rows[rowHeaderDefault])
	}
	l.colLinkTable = make(map[int]map[string]string)
	l.colAliasMap = make(map[int]map[string]string)
	if len(rows) > rowHeaderLink {
		if err := l.parseLink(rows[rowHeaderLink]); err != nil {
			return err
		}
	}
	for rowIdx := headerRows; rowIdx < len(rows); rowIdx++ {
		row := rows[rowIdx]
		if len(row) == 0 || strings.TrimSpace(row[0]) == "" {
			continue
		}
		if err := l.parseData(sheet, rowIdx+1, row); err != nil {
			return err
		}
	}
	return nil
}

func (l *rowLoader[K, T]) afterLoad() error     { return nil }
func (l *rowLoader[K, T]) check(_ *Table) error { return nil }

func (l *rowLoader[K, T]) GetById(id K) T {
	return l.data[id]
}

func (l *rowLoader[K, T]) TryGetById(id K) (T, bool) {
	v, ok := l.data[id]
	return v, ok
}

func (l *rowLoader[K, T]) Len() int {
	return len(l.data)
}

func (l *rowLoader[K, T]) List() []T {
	return l.list
}

func (l *rowLoader[K, T]) All() iter.Seq2[K, T] {
	return func(yield func(K, T) bool) {
		for k, v := range l.data {
			if !yield(k, v) {
				return
			}
		}
	}
}

func (l *rowLoader[K, T]) Range(f func(k K, v T) bool) {
	for k, v := range l.data {
		if !f(k, v) {
			break
		}
	}
}

func elemType[T any]() reflect.Type {
	tt := reflect.TypeFor[T]()
	if tt.Kind() == reflect.Ptr {
		return tt.Elem()
	}
	return tt
}

func (l *rowLoader[K, T]) parseHeader(row []string) error {
	if len(row) == 0 {
		return errors.New("header row is empty")
	}
	if strings.TrimSpace(row[0]) != idColumnName {
		return fmt.Errorf("row[0] must be named %q, got %q", idColumnName, row[0])
	}
	headerIdx := make(map[string]int, len(row))
	for i, name := range row {
		name = strings.TrimSpace(name)
		if name != "" {
			headerIdx[name] = i
		}
	}

	l.cols = nil
	l.colByTag = make(map[string]colMeta)
	tt := elemType[T]()
	for i := range tt.NumField() {
		field := tt.Field(i)
		tag := strings.Split(field.Tag.Get(tagJSON), ",")[0]
		if tag == "" || tag == tagIgnore {
			continue
		}
		colIdx, ok := headerIdx[tag]
		if !ok {
			return fmt.Errorf("column %q (struct field %s) not found in header", tag, field.Name)
		}
		meta := colMeta{
			jsonName:  tag,
			colIdx:    colIdx,
			fieldType: field.Type,
		}
		l.cols = append(l.cols, meta)
		l.colByTag[tag] = meta
	}
	if _, ok := l.colByTag[idColumnName]; !ok {
		return errors.New("struct must define a field with json:\"id\"")
	}
	return nil
}

func (l *rowLoader[K, T]) parseDefault(row []string) {
	for _, meta := range l.cols {
		if meta.colIdx < len(row) {
			l.colDefaultVals[meta.colIdx] = strings.TrimSpace(row[meta.colIdx])
		}
	}
}

func (l *rowLoader[K, T]) parseLink(row []string) error {
	for _, meta := range l.cols {
		if meta.colIdx >= len(row) {
			continue
		}
		linkVal := strings.TrimSpace(row[meta.colIdx])
		if linkVal == "" {
			continue
		}
		if subTables := strings.SplitN(linkVal, nestTag, 2); len(subTables) == 2 {
			subRows, err := l.readSubExcelSheet(subTables[0], subTables[1])
			if err != nil {
				return err
			}
			if meta.fieldType.Kind() != reflect.Ptr {
				return fmt.Errorf("nested sub-table column %q must be pointer type", meta.jsonName)
			}
			if l.colLinkTable[meta.colIdx] == nil {
				l.colLinkTable[meta.colIdx] = make(map[string]string)
			}
			elemName := meta.fieldType.Elem().Name()
			switch {
			case strings.HasPrefix(elemName, typePrefixAList):
				for i, subRow := range subRows {
					if i == 0 || len(subRow) < 2 {
						continue
					}
					k := strings.TrimSpace(subRow[0])
					v := strings.TrimSpace(subRow[1])
					if l.colLinkTable[meta.colIdx][k] == "" {
						l.colLinkTable[meta.colIdx][k] = "[" + v + "]"
					} else {
						cur := l.colLinkTable[meta.colIdx][k]
						l.colLinkTable[meta.colIdx][k] = cur[:len(cur)-1] + "," + v + "]"
					}
				}
			case strings.HasPrefix(elemName, typePrefixAMap):
				for i, subRow := range subRows {
					if i == 0 || len(subRow) < 3 {
						continue
					}
					k := strings.TrimSpace(subRow[0])
					mk := strings.TrimSpace(subRow[1])
					mv := strings.TrimSpace(subRow[2])
					if l.colLinkTable[meta.colIdx][k] == "" {
						l.colLinkTable[meta.colIdx][k] = "{\"" + mk + "\":" + mv + "}"
					} else {
						cur := l.colLinkTable[meta.colIdx][k]
						l.colLinkTable[meta.colIdx][k] = cur[:len(cur)-1] + ",\"" + mk + "\":" + mv + "}"
					}
				}
			default:
				return fmt.Errorf("nested sub-table column %q must be gsmodel.AList or gsmodel.AMap, got %s", meta.jsonName, elemName)
			}
		} else if nameAlias := strings.SplitN(linkVal, aliasTag, 2); len(nameAlias) == 2 {
			rows, err := l.readSubExcelSheet(nameAlias[0], nameAlias[1])
			if err != nil {
				return err
			}
			if l.colAliasMap[meta.colIdx] == nil {
				l.colAliasMap[meta.colIdx] = make(map[string]string)
			}
			for i, aliasRow := range rows {
				if i == 0 || len(aliasRow) < 2 {
					continue
				}
				aliasKey := strings.TrimSpace(aliasRow[0])
				realVal := strings.TrimSpace(aliasRow[1])
				if aliasKey != "" {
					l.colAliasMap[meta.colIdx][aliasKey] = realVal
				}
			}
		} else {
			return fmt.Errorf("column %q link %q must use '+' (sub-table) or '=' (alias)", meta.jsonName, linkVal)
		}
	}
	return nil
}

func (l *rowLoader[K, T]) readSubExcelSheet(excelRef, sheetName string) ([][]string, error) {
	excelRef = strings.TrimSpace(excelRef)
	sheetName = strings.TrimSpace(sheetName)

	var subFileFs *excelize.File
	sameFile := excelRef == ""
	if sameFile {
		subFileFs = l.fileFs
	} else {
		if !strings.HasSuffix(strings.ToLower(excelRef), excelExt) {
			excelRef += excelExt
		}
		targetPath := excelRef
		if !filepath.IsAbs(targetPath) {
			targetPath = filepath.Join(filepath.Dir(l.excelName), targetPath)
		}
		if filepath.Clean(targetPath) == filepath.Clean(l.excelName) {
			sameFile = true
			subFileFs = l.fileFs
		} else {
			f, err := excelize.OpenFile(targetPath)
			if err != nil {
				return nil, fmt.Errorf("open linked excel %q (sheet %q): %w", targetPath, sheetName, err)
			}
			subFileFs = f
			defer func() { _ = f.Close() }()
		}
	}
	rows, err := subFileFs.GetRows(sheetName)
	if err != nil {
		return nil, fmt.Errorf("read linked sheet %q in %q: %w", sheetName, excelRef, err)
	}
	return rows, nil
}

func (l *rowLoader[K, T]) parseData(sheet string, lineNum int, row []string) error {
	rowObj := make(map[string]any, len(l.cols))
	var rawID string
	for _, meta := range l.cols {
		var val string
		if meta.colIdx < len(row) {
			val = strings.TrimSpace(row[meta.colIdx])
		}
		if val == "" {
			val = l.colDefaultVals[meta.colIdx]
		}
		if aliasMap, ok := l.colAliasMap[meta.colIdx]; ok && val != "" {
			if realVal, hit := aliasMap[val]; hit {
				val = realVal
			}
		}
		if linkData, ok := l.colLinkTable[meta.colIdx]; ok {
			if subRowData, hit := linkData[strings.TrimSpace(row[0])]; hit {
				val = subRowData
			}
		}
		if meta.jsonName == idColumnName {
			rawID = val
		}
		parsed, err := parseCellValue(meta.fieldType, val)
		if err != nil {
			return fmt.Errorf("sheet %q row %d col %q (%q): %w", sheet, lineNum, meta.jsonName, val, err)
		}
		if parsed != nil {
			rowObj[meta.jsonName] = parsed
		}
	}

	rawJSON, err := json.Marshal(rowObj)
	if err != nil {
		return fmt.Errorf("sheet %q row %d marshal: %w", sheet, lineNum, err)
	}

	var entry T
	if reflect.TypeFor[T]().Kind() == reflect.Ptr {
		ptr := reflect.New(elemType[T]())
		if err := json.Unmarshal(rawJSON, ptr.Interface()); err != nil {
			return fmt.Errorf("sheet %q row %d unmarshal: %w", sheet, lineNum, err)
		}
		entry = ptr.Interface().(T)
	} else {
		if err := json.Unmarshal(rawJSON, &entry); err != nil {
			return fmt.Errorf("sheet %q row %d unmarshal: %w", sheet, lineNum, err)
		}
	}

	key, err := parseKey[K](rawID)
	if err != nil {
		return fmt.Errorf("sheet %q row %d id %q: %w", sheet, lineNum, rawID, err)
	}
	if _, dup := l.data[key]; dup {
		return fmt.Errorf("sheet %q row %d duplicate id %v", sheet, lineNum, key)
	}
	l.data[key] = entry
	l.list = append(l.list, entry)
	return nil
}

func parseCellValue(ft reflect.Type, val string) (any, error) {
	switch ft.Kind() {
	case reflect.String:
		return val, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if val == "" {
			return int64(0), nil
		}
		return strconv.ParseInt(val, 0, ft.Bits())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if val == "" {
			return uint64(0), nil
		}
		return strconv.ParseUint(val, 0, ft.Bits())
	case reflect.Float32, reflect.Float64:
		if val == "" {
			return float64(0), nil
		}
		return strconv.ParseFloat(val, ft.Bits())
	case reflect.Bool:
		if val == "" {
			return false, nil
		}
		return strconv.ParseBool(val)
	case reflect.Ptr:
		if val == "" {
			return nil, nil
		}
		return json.RawMessage(val), nil
	default:
		return nil, fmt.Errorf("unsupported column type %s", ft.String())
	}
}

func parseKey[K comparable](raw string) (K, error) {
	var zero K
	kt := reflect.TypeFor[K]()
	switch kt.Kind() {
	case reflect.String:
		return any(raw).(K), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v, err := strconv.ParseInt(raw, 0, kt.Bits())
		if err != nil {
			return zero, err
		}
		out := reflect.New(kt).Elem()
		out.SetInt(v)
		return out.Interface().(K), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v, err := strconv.ParseUint(raw, 0, kt.Bits())
		if err != nil {
			return zero, err
		}
		out := reflect.New(kt).Elem()
		out.SetUint(v)
		return out.Interface().(K), nil
	default:
		return zero, fmt.Errorf("unsupported key type %s", kt.String())
	}
}
