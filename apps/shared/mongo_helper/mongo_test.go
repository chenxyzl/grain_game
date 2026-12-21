package mongo_helper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

func TestMongo(t *testing.T) {
	// Rest of the code will go here
	// Set _client options 设置连接参数
	//clientOptions := options.Client().ApplyURI("mongodb://root:xxxxxxxxxxxxxxxxxxxxxxx@172.20.52.158:41134/?connect=direct;authSource=admin")
	//url := mongodb+srv://<account>:<password>@<url>/?retryWrites=true&w=majority
	url := ""
	if url == "" {
		t.Skip("mongo url is empty")
	}

	err := Init(url, "test", 10, slog.Default())
	if err != nil {
		t.Error(err)
	}
	defer Close()

	filter := bson.D{{Key: "_id", Value: 1}}
	type TestStruct struct {
		Id   uint64 `bson:"_id,omitempty"`
		Name string `bson:"name"`
	}
	col := GetCollection[TestStruct]("test")
	res, err := col.FindOne(context.Background(), filter)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			res = &TestStruct{Id: 1, Name: "aaa"}
			_, err = col.InsertOne(context.TODO(), res)
			if err != nil {
				t.Error(err)
			}
			res, err = col.FindOne(context.TODO(), filter)
			if err != nil {
				t.Error(err)
			}
			if res.Name != "aaa" {
				t.Error()
			}
		} else {
			t.Error(err)
		}
	}
	fmt.Println(res)

	data, err := Transaction(context.Background(), func(sc mongo.SessionContext) (*TestStruct, error) {
		res, err := col.FindOne(sc, filter)
		if err != nil {
			t.Error(err)
		}
		res.Name = "bbb"
		_, err = col.ReplaceOne(sc, filter, res)
		if err != nil {
			t.Error(err)
		}
		res, err = col.FindOne(sc, filter)
		if err != nil {
			t.Error(err)
		}
		if res.Name != "bbb" {
			t.Error()
		}
		return res, nil
	})
	if err != nil {
		t.Error(err)
	}
	fmt.Println(data)
}
