package table

// Table holds all read-only configuration tables loaded from table/*.xlsx.
type Table struct {
	ItemTable   *itemTable   `file:"物品.xlsx;物品"`
	EffectTable *effectTable `file:"效果.xlsx;效果"`
	DropTable   *dropTable   `file:"掉落包.xlsx;掉落包"`
}
