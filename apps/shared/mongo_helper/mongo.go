package mongo_helper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"

	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/writeconcern"
)

var _init int32 = 0
var _url, _dbName string
var _client *mongo.Client
var _db *mongo.Database
var _logger *slog.Logger

func GetColByName(colName string) *mongo.Collection {
	if _db == nil {
		panic(fmt.Sprintf("mongo dn is nil, colName:%v", colName))
	}
	return _db.Collection(colName)
}

func Init(url string, dbName string, poolSize uint64, logger *slog.Logger) error {
	if !atomic.CompareAndSwapInt32(&_init, 0, 1) {
		return fmt.Errorf("repeated init mongo err, url:%v", _url)
	}
	// Rest of the code will go here
	// Set _client options 设置连接参数
	//clientOptions := options.Client().ApplyURI("mongodb://root:xxxxxxxxxxxxxxxxxxxxxxx@172.20.52.158:41134/?connect=direct;authSource=admin")
	clientOptions := options.Client().ApplyURI(url).SetMaxPoolSize(poolSize)

	// Connect to MongoDB 连接数据库
	client, err := mongo.Connect(context.TODO(), clientOptions)
	if err != nil {
		return errors.Join(err, fmt.Errorf("connect to mongo err, url:%v", url))
	}
	// Check the connection 测试连接
	err = client.Ping(context.TODO(), nil)
	if err != nil {
		return errors.Join(err, fmt.Errorf("ping to mongo connect err, url:%v", url))
	}
	_client = client
	_db = client.Database(dbName)
	_url = url
	_dbName = dbName
	_logger = logger

	_logger.Warn("connect to mongo success", "url", url, "dbName", dbName)
	return nil
}

func Close() {
	if !atomic.CompareAndSwapInt32(&_init, 1, 0) {
		return
	}
	if _client == nil {
		return
	}
	_logger.Warn("mongo stop...")
	err := _client.Disconnect(context.TODO())
	if err != nil {
		_logger.Error("mongo stop err", "url", _url, "dbName", _dbName, "err", err)
	} else {
		_logger.Warn("mongo stop success", "url", _url, "dbName", _dbName)
	}
	_db = nil
	_client = nil
}

// Collection 提供强类型的泛型 MongoDB 集合操作封装。
type Collection[T any] struct {
	col *mongo.Collection
}

// GetCollection 按集合名获取强类型 Collection[T]。
func GetCollection[T any](colName string) *Collection[T] {
	return &Collection[T]{col: GetColByName(colName)}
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

// FindByIDs 按 _id 列表批量查询文档。
func FindByIDs[ID comparable, T any](ctx context.Context, col *mongo.Collection, ids []ID, opts ...*options.FindOptions) ([]*T, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return FindMany[T](ctx, col, map[string]any{"_id": map[string]any{"$in": ids}}, opts...)
}

// Transaction 在强类型 MongoDB 事务中执行回调，返回 (T, error) 并正确透传 mongo.SessionContext。
func Transaction[T any](ctx context.Context, f func(sc mongo.SessionContext) (T, error)) (T, error) {
	var zero T
	if _client == nil {
		return zero, fmt.Errorf("mongo client not connect")
	}
	opts := options.Transaction().SetWriteConcern(writeconcern.Majority())
	session, err := _client.StartSession()
	if err != nil {
		_logger.Error("Error starting a session", "err", err)
		return zero, err
	}
	defer session.EndSession(ctx)

	raw, err := session.WithTransaction(ctx, func(sc mongo.SessionContext) (any, error) {
		return f(sc)
	}, opts)
	if err != nil {
		return zero, err
	}
	if raw == nil {
		return zero, nil
	}
	return raw.(T), nil
}
