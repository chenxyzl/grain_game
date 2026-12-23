# grain_game

基于 Go 1.27 和 Grain v1.3.1 的多人开放世界服务端示例。Auth 提供 HTTPS 账号认证、一次性入服票据与多协议端点下发，Gate 通过统一帧协议同时承载 WebSocket/WSS（Web）、TCP+TLS（PC）与 KCP/UDP+AES-256（移动端）接入、首帧认证与视野订阅，Game 承载角色、邮件、背包、任务、成长与赛季榜，World 承载 Avatar、NPC、战斗、子弹与分区，Housing 承载开放世界地块与跨区庄园，另含 Social、Match、Trade 领域服务及 Godot 4 3D 客户端。默认开发配置仍保留游客快速体验，正式配置（`config/release.toml`）已关闭游客入口。

## 运行 3D 小世界

准备好下方依赖与配置后，在 WSL 运行 `bash tools/small-world.sh`。看到 Ready 后用 Godot 4 导入 [client/project.godot](client/project.godot)，按 F5。脚本已启动双 World、Game 和 Gate，无需重复执行后面的单 World 示例。

![Godot 联机演示](docs/images/frontier.png)

## 文档导航

| 任务 | 阅读入口 |
|---|---|
| 新 AI 接手项目、定位代码及复现验证 | [开发交接](docs/handoff.md) |
| 按优先级实施、验收与追踪进度 | [实施清单](docs/roadmap.md) |
| 规划登录授权、角色归属与 Home 拆分 | [Auth、Game、World 与 Housing 设计](docs/server-design.md) |
| 操作 3D 客户端、验证跨区 | [Godot 客户端](docs/client.md) |
| 理解进程、模块、功能和调用链 | [架构与实现](docs/architecture.md) |
| 理解空间索引、模拟、热点、迁移和协议 | [开放世界](docs/world.md) |
| 部署双 World、监控、压测和排障 | [运行与验证手册](docs/operations.md) |
| 修改代码时维护文档 | [协作约定](AGENTS.md) |

从仓库根目录运行下方命令。先准备 Go 1.27、etcd、MongoDB 和 Redis。生成代码已提交，普通构建不需要 protoc。默认只在本机使用游客凭据，尚未接入正式账号系统。

## 本地数据库配置

首次配置时，若 config/secret.toml 不存在，将 config/secret.example.toml 复制为 config/secret.toml，并执行 `chmod 600 config/secret.toml`。填写连接参数，密码单独填写。启动时依次传入 `-c config/base.toml -c config/dev.toml -c config/secret.toml`。

环境变量 GRAIN_MONGO_URI、GRAIN_MONGO_USERNAME、GRAIN_MONGO_PASSWORD、GRAIN_REDIS_ADDR、GRAIN_REDIS_USERNAME、GRAIN_REDIS_PASSWORD 优先于文件，空值也会覆盖。加载成功后通过 `config.Mongo()` 和 `config.Redis()` 获取参数，避免记录返回值。

模型开发参见 [gsgen 持久化](docs/architecture.md#gsgen-持久化)与 [make model 验证](docs/operations.md#gsgen-模型生成及验证)。

## 游客签到和排行榜

启动本地 etcd（127.0.0.1:2379），按上文配置 MongoDB 和 Redis。依次在四个终端从仓库根目录执行，等待就绪检查返回 HTTP 204 后运行 Robot。

```sh
go run ./apps/world/cmd -c config/base.toml -c config/dev.toml
go run ./apps/game/cmd -c config/base.toml -c config/dev.toml -c config/secret.toml
go run ./apps/gate/cmd -c config/base.toml -c config/dev.toml
curl -fsS http://127.0.0.1:8080/readyz
go run ./apps/robot
```

Gate 默认监听 127.0.0.1:8080，可设置 GRAIN_GATE_PORT 并给 Robot 传入 `-url ws://127.0.0.1:8080/ws`。游客模式仅用于本地演示。Robot 默认每次创建新游客，可在同一终端执行一次 `export GRAIN_ROBOT_KEY=$(openssl rand -hex 32)` 后重复运行以复用身份。请勿公开游客密钥。

Robot 会写入真实数据。MongoDB 使用 app 同名数据库的 player 集合，按 UTC 日期原子累计签到天数。Redis 使用 app:rank 前缀，基于 chenxyzl/rank v1.0.0 展示前十名。榜单写入失败时返回 rank_pending，重新签到会用累计天数重新同步。当前没有后台补偿任务。
