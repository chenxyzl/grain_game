package mongo_helper

import (
	"context"

	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// Collection 提供强类型的泛型 MongoDB 集合操作封装。
type Collection[T any] struct {
	col *mongo.Collection
}

// WrapCollection 将已有 *mongo.Collection 包装为强类型 Collection[T]。
func WrapCollection[T any](col *mongo.Collection) *Collection[T] {
	return &Collection[T]{col: col}
}

func (c *Collection[T]) Raw() *mongo.Collection {
	return c.col
}

func (c *Collection[T]) FindOne(ctx context.Context, filter any, opts ...*options.FindOneOptions) (*T, error) {
	return FindOne[T](ctx, c.col, filter, opts...)
}

func (c *Collection[T]) FindMany(ctx context.Context, filter any, opts ...*options.FindOptions) ([]*T, error) {
	return FindMany[T](ctx, c.col, filter, opts...)
}

func (c *Collection[T]) InsertOne(ctx context.Context, doc *T, opts ...*options.InsertOneOptions) (*mongo.InsertOneResult, error) {
	result, err := c.col.InsertOne(ctx, doc, opts...)
	if err == nil {
		cleanLoaded(doc)
	}
	return result, err
}

func (c *Collection[T]) ReplaceOne(ctx context.Context, filter any, doc *T, opts ...*options.ReplaceOptions) (*mongo.UpdateResult, error) {
	return c.col.ReplaceOne(ctx, filter, doc, opts...)
}

// FindOne 查询并解码单条文档为 *T。
func FindOne[T any](ctx context.Context, col *mongo.Collection, filter any, opts ...*options.FindOneOptions) (*T, error) {
	var doc T
	if err := col.FindOne(ctx, filter, opts...).Decode(&doc); err != nil {
		return nil, err
	}
	cleanLoaded(&doc)
	return &doc, nil
}

// FindMany 查询并解码多条文档为 []*T，自动关闭 cursor。
func FindMany[T any](ctx context.Context, col *mongo.Collection, filter any, opts ...*options.FindOptions) ([]*T, error) {
	cursor, err := col.Find(ctx, filter, opts...)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)

	var docs []*T
	for cursor.Next(ctx) {
		var doc T
		if err := cursor.Decode(&doc); err != nil {
			return nil, err
		}
		cleanLoaded(&doc)
		docs = append(docs, &doc)
	}
	if err := cursor.Err(); err != nil {
		return nil, err
	}
	return docs, nil
}
