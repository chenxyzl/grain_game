package config

import (
	"encoding/json"
	"errors"
	"github.com/chenxyzl/gsgen/gsmodel"
	"github.com/spf13/viper"
	"os"
	"sync/atomic"
)

type Gate struct {
	wsPath string `json:"wsPath"`
}

type Config struct {
	app      string                 `toml:"app"`
	version  string                 `json:"version"`
	zoneId   uint64                 `json:"zoneId"`
	tableDir string                 `json:"tableDir"`
	etcd     *gsmodel.AList[string] `json:"etcd"`
	gate     *Gate                  `json:"gate"`
}

var (
	globalConfig      atomic.Pointer[snapshot] //配置数据
	globalConfigFiles []string
)

func Get() *Config {
	s := globalConfig.Load()
	if s == nil {
		return nil
	}
	return s.public
}

func Init(configFiles ...string) {
	globalConfigFiles = configFiles
}

func Reload() error {
	err := loadFile()
	if err == nil {
		return nil
	}
	if globalConfig.Load() == nil {
		return errors.Join(err, errors.New("first load config err"))
	} else {
		return errors.Join(err, errors.New("reload config err"))
	}
}

// load config file, will fire OnLoadData event
func loadFile() error {
	//
	viper.Reset()
	//
	viper.SetConfigType("toml") // or viper.SetConfigType("YAML")
	//
	for _, file := range globalConfigFiles {
		fd, err := os.Open(file)
		if err != nil {
			return err
		}
		//noinspection GoUnhandledErrorResult
		defer fd.Close()
		//
		err = viper.MergeConfig(fd)
		if err != nil {
			return errors.New("cannot parse config file: " + file)
		}
	}

	s, err := viper.MarshalToString("json")
	if err != nil {
		return err
	}

	conf := &Config{}
	err = json.Unmarshal([]byte(s), conf)
	if err != nil {
		return err
	}
	next := &snapshot{public: conf}
	if err := json.Unmarshal([]byte(s), &next.private); err != nil {
		return errors.New("invalid database configuration")
	}
	next.private.applyEnv()
	globalConfig.Store(next)
	return nil
}
