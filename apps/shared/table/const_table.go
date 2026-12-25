package table

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	ConstValTypeInt    = "int"
	ConstValTypeString = "string"
	ConstValTypeBool   = "bool"

	ConstStarterGold              = "starter_gold"
	ConstWelcomeMailTemplateID    = "welcome_mail_template_id"
	ConstOverflowMailTemplateID   = "overflow_mail_template_id"
	ConstSeasonSettleMailTemplate = "season_settle_mail_template_id"
	ConstMaxMailboxSize           = "max_mailbox_size"
	ConstDefaultMailTTLDays       = "default_mail_ttl_days"
)

type ConstElem struct {
	id         string `json:"id"`
	name       string `json:"name"`
	des        string `json:"des"`
	valType    string `json:"valType"`
	value      string `json:"value"`
	parsedInt  int64  `json:"-"`
	parsedBool bool   `json:"-"`
}

type constTable struct {
	rowLoader[string, *ConstElem] `in:"-"`
}

func (x *constTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *ConstElem) bool {
		vt := strings.ToLower(strings.TrimSpace(v.GetValType()))
		if vt == "" {
			vt = ConstValTypeString
		}
		v.setValType(vt)
		raw := strings.TrimSpace(v.GetValue())
		switch vt {
		case ConstValTypeInt:
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				firstErr = fmt.Errorf("const %q invalid int value %q: %w", k, raw, err)
				return false
			}
			v.setParsedInt(n)
		case ConstValTypeBool:
			b, err := strconv.ParseBool(raw)
			if err != nil {
				firstErr = fmt.Errorf("const %q invalid bool value %q: %w", k, raw, err)
				return false
			}
			v.setParsedBool(b)
		case ConstValTypeString:
		default:
			firstErr = fmt.Errorf("const %q unknown valType %q", k, vt)
			return false
		}
		return true
	})
	return firstErr
}

func (x *constTable) GetInt64(key string, fallback int64) int64 {
	if x == nil {
		return fallback
	}
	v := x.GetById(key)
	if v == nil || v.GetValType() != ConstValTypeInt {
		return fallback
	}
	return v.GetParsedInt()
}

func (x *constTable) GetInt32(key string, fallback int32) int32 {
	return int32(x.GetInt64(key, int64(fallback)))
}

func (x *constTable) GetBool(key string, fallback bool) bool {
	if x == nil {
		return fallback
	}
	v := x.GetById(key)
	if v == nil || v.GetValType() != ConstValTypeBool {
		return fallback
	}
	return v.GetParsedBool()
}

func (x *constTable) GetString(key string, fallback string) string {
	if x == nil {
		return fallback
	}
	v := x.GetById(key)
	if v == nil {
		return fallback
	}
	return v.GetValue()
}
