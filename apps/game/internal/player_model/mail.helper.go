package player_model

import (
	"context"
	"errors"
	"fmt"
	"grain_game/apps/shared/mongo_helper"
)

const maxBatchLoadMails = 100

// LoadMailsByUids 批量获取邮件
// 一次最多批量获取100封邮件
func LoadMailsByUids(uids []uint64) ([]*Mail, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	if len(uids) > maxBatchLoadMails {
		logger.Warn("batch load mails by uids len too big", "max", maxBatchLoadMails, "now", len(uids))
		uids = uids[:maxBatchLoadMails]
	}
	mails, err := mongo_helper.FindByIDs[uint64, Mail](context.Background(), db.Collection("mail"), uids)
	if err != nil {
		return nil, errors.Join(err, fmt.Errorf("batch load mails by id fail, uids:%v", uids))
	}
	return mails, nil
}
