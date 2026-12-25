package social

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/shared/mongo_helper"
	model "grain_game/apps/social/internal/social_model"
)

const guildNameIndexName = "uniq_guild_name_lower"

// SocialStore persists friend lists and guilds via gsgen incremental updates.
type SocialStore interface {
	LoadAll(ctx context.Context) ([]*model.FriendListDoc, []*model.GuildDoc, error)
	LoadFriendByID(ctx context.Context, charID int64) (*model.FriendListDoc, error)
	LoadGuildByID(ctx context.Context, guildID string) (*model.GuildDoc, error)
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

// EnsureIndexes creates the unique partial index on normalized guild nameLower.
func (s *MongoSocialStore) EnsureIndexes(ctx context.Context) error {
	_, err := s.guilds.Raw().Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "nameLower", Value: 1}},
		Options: options.Index().
			SetUnique(true).
			SetName(guildNameIndexName).
			SetPartialFilterExpression(bson.M{"nameLower": bson.M{"$exists": true, "$gt": ""}}),
	})
	return err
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

func (s *MongoSocialStore) LoadFriendByID(ctx context.Context, charID int64) (*model.FriendListDoc, error) {
	doc, err := s.friends.FindOne(ctx, bson.M{"_id": charID})
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return doc, err
}

func (s *MongoSocialStore) LoadGuildByID(ctx context.Context, guildID string) (*model.GuildDoc, error) {
	doc, err := s.guilds.FindOne(ctx, bson.M{"_id": guildID})
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return doc, err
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
