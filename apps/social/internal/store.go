package social

import (
	"context"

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
