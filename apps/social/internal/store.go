package social

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"grain_game/apps/shared/mongo_helper"
	model "grain_game/apps/social/internal/social_model"
)

// SocialStore persists friend lists and guilds via gsgen incremental updates.
type SocialStore interface {
	LoadAll(ctx context.Context) ([]*model.FriendListDoc, []*model.GuildDoc, error)
	InsertFriendList(ctx context.Context, doc *model.FriendListDoc) error
	SaveFriendListDirty(ctx context.Context, doc *model.FriendListDoc) error
	InsertGuild(ctx context.Context, doc *model.GuildDoc) error
	SaveGuildDirty(ctx context.Context, doc *model.GuildDoc) error
}

// MongoSocialStore stores friends and guilds in "social_friend" and "social_guild" collections.
type MongoSocialStore struct {
	friends *mongo_helper.Collection[model.FriendListDoc]
	guilds  *mongo_helper.Collection[model.GuildDoc]
}

func NewMongoSocialStore(db *mongo.Database) *MongoSocialStore {
	return &MongoSocialStore{
		friends: mongo_helper.WrapCollection[model.FriendListDoc](db.Collection("social_friend")),
		guilds:  mongo_helper.WrapCollection[model.GuildDoc](db.Collection("social_guild")),
	}
}

func (s *MongoSocialStore) LoadAll(ctx context.Context) ([]*model.FriendListDoc, []*model.GuildDoc, error) {
	fls, err := s.friends.FindMany(ctx, bson.M{})
	if err != nil {
		return nil, nil, err
	}
	guilds, err := s.guilds.FindMany(ctx, bson.M{})
	if err != nil {
		return nil, nil, err
	}
	return fls, guilds, nil
}

func (s *MongoSocialStore) InsertFriendList(ctx context.Context, doc *model.FriendListDoc) error {
	_, err := s.friends.InsertOne(ctx, doc)
	return err
}

func (s *MongoSocialStore) SaveFriendListDirty(ctx context.Context, doc *model.FriendListDoc) error {
	return mongo_helper.SaveDirty(ctx, s.friends.Raw(), bson.M{"_id": doc.GetId()}, doc)
}

func (s *MongoSocialStore) InsertGuild(ctx context.Context, doc *model.GuildDoc) error {
	_, err := s.guilds.InsertOne(ctx, doc)
	return err
}

func (s *MongoSocialStore) SaveGuildDirty(ctx context.Context, doc *model.GuildDoc) error {
	return mongo_helper.SaveDirty(ctx, s.guilds.Raw(), bson.M{"_id": doc.GetId()}, doc)
}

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
