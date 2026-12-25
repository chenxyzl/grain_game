package table

// Table holds all read-only configuration tables loaded from table/*.xlsx.
type Table struct {
	ItemTable      *itemTable      `file:"物品.xlsx;物品"`
	EffectTable    *effectTable    `file:"效果.xlsx;效果"`
	DropTable      *dropTable      `file:"掉落包.xlsx;掉落包"`
	ConditionTable *conditionTable `file:"条件.xlsx;条件"`
	ConstTable     *constTable     `file:"常量.xlsx;常量"`
	MailTable      *mailTable      `file:"邮件.xlsx;邮件"`
}
