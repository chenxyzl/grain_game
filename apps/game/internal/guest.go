package internal

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/mongo_helper"
)

// Competing first visits and check-ins retry from a fresh document. The UTC
// date is fixed across retries so one request cannot award two days.
func (s *Services) load(uid uint64, checkIn bool) (*model.Player, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	today := time.Now().UTC().Format(time.DateOnly)
	players := mongo_helper.WrapCollection[model.Player](s.players)
	for {
		filter := bson.M{"_id": uid}
		p, err := players.FindOne(ctx, filter)
		fresh := errors.Is(err, mongo.ErrNoDocuments)
		if fresh {
			p = new(model.Player)
			p.SetUid(uid)
		} else if err != nil {
			return nil, err
		}
		if p.GetBase() == nil {
			p.SetBase(new(model.Base))
		}
		if p.GetBase().GetName() == "" {
			p.GetBase().SetName("Guest")
			filter["base.name"] = bson.M{"$in": bson.A{nil, ""}}
		}
		if checkIn && p.GetLastDay() < today {
			previous := p.GetLastDay()
			filter["lastDay"] = previous
			if previous == "" {
				filter["lastDay"] = bson.M{"$in": bson.A{nil, ""}}
			}
			p.SetDays(p.GetDays() + 1)
			p.SetLastDay(today)
		}
		if fresh {
			_, err = players.InsertOne(ctx, p)
			if mongo.IsDuplicateKeyError(err) {
				continue
			}
		} else {
			err = mongo_helper.SaveDirty(ctx, s.players, filter, p)
			if errors.Is(err, mongo.ErrNoDocuments) {
				continue
			}
		}
		return p, err
	}
}
