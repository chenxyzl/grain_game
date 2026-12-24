package mock

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	model "grain_game/apps/social/internal/social_model"
)

// MemorySocialStore is a BSON-backed in-memory SocialStore for single-actor restart tests.
type MemorySocialStore struct {
	friends         map[int64][]byte
	guilds          map[string][]byte
	LastFriendDelta bson.M
	LastGuildDelta  bson.M
	SaveCount       int
}

func NewMemorySocialStore() *MemorySocialStore {
	return &MemorySocialStore{
		friends: make(map[int64][]byte),
		guilds:  make(map[string][]byte),
	}
}

func (s *MemorySocialStore) LoadAll(_ context.Context) ([]*model.FriendListDoc, []*model.GuildDoc, error) {
	fls := make([]*model.FriendListDoc, 0, len(s.friends))
	for _, b := range s.friends {
		var doc model.FriendListDoc
		if err := bson.Unmarshal(b, &doc); err != nil {
			return nil, nil, err
		}
		doc.CleanDirty()
		fls = append(fls, &doc)
	}
	guilds := make([]*model.GuildDoc, 0, len(s.guilds))
	for _, b := range s.guilds {
		var doc model.GuildDoc
		if err := bson.Unmarshal(b, &doc); err != nil {
			return nil, nil, err
		}
		doc.CleanDirty()
		guilds = append(guilds, &doc)
	}
	return fls, guilds, nil
}

func (s *MemorySocialStore) InsertFriendList(_ context.Context, doc *model.FriendListDoc) error {
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.friends[doc.GetId()] = b
	doc.CleanDirty()
	s.SaveCount++
	return nil
}

func (s *MemorySocialStore) SaveFriendListDirty(_ context.Context, doc *model.FriendListDoc) error {
	delta := bson.M{}
	doc.BuildBson(delta, "")
	if len(delta) == 0 {
		return nil
	}
	if _, ok := s.friends[doc.GetId()]; !ok {
		return errors.New("friend list document not found")
	}
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.friends[doc.GetId()] = b
	s.LastFriendDelta = delta
	doc.CleanDirty()
	s.SaveCount++
	return nil
}

func (s *MemorySocialStore) InsertGuild(_ context.Context, doc *model.GuildDoc) error {
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.guilds[doc.GetId()] = b
	doc.CleanDirty()
	s.SaveCount++
	return nil
}

func (s *MemorySocialStore) SaveGuildDirty(_ context.Context, doc *model.GuildDoc) error {
	delta := bson.M{}
	doc.BuildBson(delta, "")
	if len(delta) == 0 {
		return nil
	}
	if _, ok := s.guilds[doc.GetId()]; !ok {
		return errors.New("guild document not found")
	}
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.guilds[doc.GetId()] = b
	s.LastGuildDelta = delta
	doc.CleanDirty()
	s.SaveCount++
	return nil
}
