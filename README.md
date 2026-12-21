# grain_game
- ~~gsgen.gen的整理接入 完成~~
- ~~gsmodel.db的整理接入 完成~~
- ~~gsmodel.config整理接入 完成~~
- todo gsmode.table(csv/excel直接解析)整理接入
- todo rpc分发整理
- todo demo业务整理(卡牌/slg)+实现
- todo 压力测试
- todo 文档整理+readme整理

## 本地数据库配置

首次配置时，若 config/secret.toml 不存在，将 config/secret.example.toml 复制为 config/secret.toml，并执行 `chmod 600 config/secret.toml`。填写连接参数，密码单独填写。启动时依次传入 `-c config/base.toml -c config/dev.toml -c config/secret.toml`。

环境变量 GRAIN_MONGO_URI、GRAIN_MONGO_USERNAME、GRAIN_MONGO_PASSWORD、GRAIN_REDIS_ADDR、GRAIN_REDIS_USERNAME、GRAIN_REDIS_PASSWORD 优先于文件，空值也会覆盖。加载成功后通过 `config.Mongo()` 和 `config.Redis()` 获取参数，避免记录返回值。
