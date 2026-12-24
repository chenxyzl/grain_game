package utils

import (
	"grain_game/proto/gen/ret"
	"strings"
)

func MustTrue(b bool, des ...string) {
	if !b {
		des = append(des, "must true")
		panic(ret.NewError(ret.Code_isFalse, strings.Join(des, ",")))
	}
}
