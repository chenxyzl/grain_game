package table

// Table holds all read-only configuration tables loaded from table/*.xlsx.
type Table struct {
	ItemTable         *itemTable         `file:"物品.xlsx;物品"`
	EffectTable       *effectTable       `file:"效果.xlsx;效果"`
	DropTable         *dropTable         `file:"掉落包.xlsx;掉落包"`
	ConditionTable    *conditionTable    `file:"条件.xlsx;条件"`
	ConstTable        *constTable        `file:"常量.xlsx;常量"`
	MailTable         *mailTable         `file:"邮件.xlsx;邮件"`
	StatePresetTable  *statePresetTable  `file:"状态预设.xlsx;状态预设"`
	CombatEffectTable *combatEffectTable `file:"战斗效果.xlsx;战斗效果"`
	AuraTable         *auraTable         `file:"光环.xlsx;光环"`
	ReactionTable     *reactionTable     `file:"状态反应.xlsx;状态反应"`
	SkillTable        *skillTable        `file:"技能.xlsx;技能"`
	MonsterTable      *monsterTable      `file:"怪物.xlsx;怪物"`
	CityTable         *cityTable         `file:"主城.xlsx;主城"`
	SectTable         *sectTable         `file:"门派.xlsx;门派"`
	MartialTable      *martialTable      `file:"心法.xlsx;心法"`
	AcupointTable     *acupointTable     `file:"奇穴.xlsx;奇穴"`
	RaidTable         *raidTable         `file:"副本.xlsx;副本"`
	BossPhaseTable    *bossPhaseTable    `file:"Boss阶段.xlsx;Boss阶段"`
	ForgeRecipeTable  *forgeRecipeTable  `file:"打造配方.xlsx;打造配方"`
	AffixPoolTable    *affixPoolTable    `file:"词条池.xlsx;词条池"`
}
