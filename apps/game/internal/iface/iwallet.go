package iface

type IWallet interface {
	IPlayerModule
	Balance(c CurrencyType) int64
	HasTx(txID string) bool
	Credit(txID string, c CurrencyType, amount int64) (int64, error)
	Debit(txID string, c CurrencyType, amount int64) (int64, error)
}
