package mongo_helper

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/shared/config"
)

// Connect connects to MongoDB using layered private configuration (base/dev/release + secret/env)
// and returns an error when no MongoDB URI is configured.
func Connect(ctx context.Context) (*mongo.Client, *mongo.Database, error) {
	uri, _, _ := config.Mongo()
	if uri == "" {
		return nil, nil, errors.New("MongoDB configuration required")
	}
	return ConnectOptional(ctx)
}

// ConnectOptional connects to MongoDB using the layered config (base/dev/release + secret/env).
// When no MongoDB URI is configured, it returns (nil, nil, nil) so callers can gracefully fall back
// to in-memory operation in minimal local setups or tests.
func ConnectOptional(ctx context.Context) (*mongo.Client, *mongo.Database, error) {
	uri, user, password := config.Mongo()
	if uri == "" {
		return nil, nil, nil
	}
	opts := options.Client().ApplyURI(uri)
	if user != "" {
		opts.SetAuth(options.Credential{Username: user, Password: password, AuthSource: "admin"})
	}
	client, err := mongo.Connect(ctx, opts)
	if err != nil {
		return nil, nil, errors.New("invalid MongoDB configuration")
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, nil, FormatPingError(err)
	}
	app := config.Get().GetApp()
	if app == "" {
		app = "grain_game"
	}
	return client, client.Database(app), nil
}
