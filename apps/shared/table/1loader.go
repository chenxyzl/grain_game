package table

// iLoader defines the lifecycle of an Excel-backed read-only configuration table.
type iLoader interface {
	load(file string) error
	afterLoad() error
	check(root *Table) error
}

// finalLoader defines a derived table assembled after all Excel tables have finished loading.
type finalLoader interface {
	load(root *Table) error
	afterLoad() error
	check(root *Table) error
}
