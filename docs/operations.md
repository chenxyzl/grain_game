# 运行、监控与故障演练

当前启动脚本运行 Gate、Game 和两个 World。仅 Game 需要玩家数据库凭据。游客模式限受控开发环境，Auth 与 Housing 见[规划](server-design.md)。

## 1. 启动开发集群

以下命令从项目根目录执行。需要 Go 1.27、可用的 etcd、MongoDB 和 Redis。按 [README](../README.md) 配置本地私有文件。Gate 不需要数据库密码。使用独立开发环境，避免与其他测试共用 app 名和 etcd 成员目录。只在一台机器上运行以下示例时，四个终端可以访问同一组回环地址。

```sh
mkdir -p bin
go build -o bin/game ./apps/game/cmd
go build -o bin/world ./apps/world/cmd
go build -o bin/gate ./apps/gate/cmd
go build -o bin/robot ./apps/robot
```

分别在四个终端启动下列进程。等两个 World 均输出启动成功且成员列表稳定再启动 Robot。

```sh
GRAIN_METRICS_ADDR=127.0.0.1:19103 bin/game -c config/base.toml -c config/dev.toml -c config/secret.toml
GRAIN_METRICS_ADDR=127.0.0.1:19101 GRAIN_REGION_SIDE=east GRAIN_PATROL_COUNT=1 bin/world -c config/base.toml -c config/dev.toml
GRAIN_METRICS_ADDR=127.0.0.1:19102 GRAIN_REGION_SIDE=west bin/world -c config/base.toml -c config/dev.toml
GRAIN_METRICS_ADDR=127.0.0.1:19100 bin/gate -c config/base.toml -c config/dev.toml
```

| 参数 | 默认值 | 生效范围 |
|---|---|---|
| GRAIN_GATE_PORT | 8080 | Gate 的 127.0.0.1 监听端口 |
| GRAIN_METRICS_ADDR | 空 | 每进程独立地址，空时关闭 |
| GRAIN_MEMBER_TTL | 10s | etcd 成员租约，至少 3 秒且为整秒 |
| GRAIN_REGION_SIDE | 空 | World 支持 east、west 或空，空时承载两侧 |
| GRAIN_PATROL_COUNT | 0 | 建议仅一台 World 启动巡逻，范围 0 到 1024 |
| GRAIN_CELL_CAP、GRAIN_SAFE_CAP、GRAIN_SAFE_RECT | 见[世界策略](world.md) | 所有 World 需一致 |

按 Ctrl+C 或发送 SIGTERM 停止。停止 Gate 后再停止 Game 和 World，最后停止依赖。测试之间保留 etcd 数据目录时，要等待已故障实例的租约过期。避免清空共享 etcd。

## 2. 功能验收

Gate 的 /readyz 在成员视图同时包含 Player、Avatar、东区和西区 Kind 时返回 HTTP 204，尚未发现时返回 503。这里只验证成员注册，不主动接触业务数据库，也无法识别尚未过期的旧成员。压测前先检查，避免只按固定延迟启动。

```sh
for i in $(seq 1 30); do curl -fsS http://127.0.0.1:8080/readyz && break; sleep 1; done
curl -fsS http://127.0.0.1:8080/readyz
```

在一轮固定等待 3 秒的测试中 Gate 已启动但 Home 未注册，48 次加入全部失败。以下样本只统计依赖就绪后的移动。

```sh
bin/robot -watch
bin/robot -players 16 -steps 40
bin/robot -players 48 -steps 50
```

watch 使用一个静止玩家校验首次 AOI 基线、序号和 NPC 位置更新，要求附近存在巡逻 NPC。综合模式为每个连接创建随机游客，零位移加入、订阅，随后每次收到移动回复再等待 100 ms。四分之一沿 X 轴移动，其余沿 Y 轴移动，每 8 次换向，步长 40 cm。支持用 -url 传入逗号分隔的多个 Gate。该模式不调用签到。不同轮次若需相同出生分布，请等上一轮实体过期或重新启动隔离测试集群。

- joined 统计成功加入数。failed 统计连接、订阅、协议、推送序号错误，或整轮无成功移动、无推送的客户端。
- moves 包含成功应答中被碰撞或限入阻挡的 blocked。crossings 按 epoch 增长统计。
- unavailable 单列移动 503，不计入移动延迟分位数。recovered 表示最后一次 503 后又收到成功移动的客户端数。failed 为 0 时仍需检查 unavailable。
- pushes 为 Robot 在等待应答时读到的推送。连接关闭时最后几条推送可能未读。

## 3. 监控

Linux Docker Compose 使用主机网络访问四个回环采集地址。先确认 9090 和 3000 未被占用。在同一个终端设置临时 Grafana 管理员密码，停止时仍需该变量。

```sh
read -rs GRAFANA_ADMIN_PASSWORD
export GRAFANA_ADMIN_PASSWORD
docker compose -f deploy/monitoring/compose.yaml up -d
curl -fsS http://127.0.0.1:19100/metrics | grep '^grain_'
curl -fsSG http://127.0.0.1:9090/api/v1/query --data-urlencode 'query=up{job="grain"}'
```

访问 [Grafana 世界服务](http://127.0.0.1:3000/d/grain-world)，用户名 admin。数据源和 14 个面板随启动加载。Prometheus 每 5 秒采集，速率图使用一分钟窗口。地址变更时同步调整 [抓取配置](../deploy/monitoring/prometheus.yml)。监控只为本机开发准备，指标接口未鉴权。Compose 没有配置长期数据卷。

```sh
docker compose -f deploy/monitoring/compose.yaml down
unset GRAFANA_ADMIN_PASSWORD
```

| 观察项 | 指标 | 诊断 |
|---|---|---|
| 成员与 Actor | grain_members、grain_actors、grain_pending_asks | 对比各节点成员数量，观察请求是否堆积 |
| 帧耗时 | grain_frame_seconds | 只计 Region 帧邮箱处理，边界协调延迟另看 Robot |
| 空间争用 | grain_lease_waits_total、grain_lease_rejections_total | 前者统计排队，后者统计超时和队列满 |
| 视野 | grain_area_batches_total、grain_area_pushes_total | World 批次和 Gate 客户端推送分别计数 |
| 网络 | grain_connections、grain_ws_bytes_total | 活跃连接数和下行 Protobuf 字节，未含 WS/TCP 头 |
| 可用性 | grain_safe_retries_total、grain_unavailable_total | 会话层实际重试次数与最终 503 |
| 进程 | process_cpu_seconds_total、go_memstats_heap_alloc_bytes | CPU 秒数的速率为使用核数，堆存量与每帧分配量不同 |

拆分前的监控验证采用本地 Prometheus 2.45.3 和 Grafana 12.1.1 二进制。三个端点均抓取成功，promtool 校验了采集配置、指标和 14 条面板表达式。Grafana API 返回 14 个面板。当前环境没有 Docker，未验证 Compose 容器启动。

## 4. 节点故障恢复

Gate 每次调用最多等待 8 秒。GetUserInfo、GetRank 和零位移 Move 最多尝试三次，每次重新解析逻辑引用，第二、三次分别退避 200、400 ms。首次读取资料可能创建默认角色，重复读取使用同一 UID。零位移会刷新存活时间。非零位移和签到不自动重发，客户端收到 503 应先查询当前状态。Grain 负责成员过期与按需激活。副本缺口等待全量广播，Gate 每秒检查超过 6 秒没有刷新的分区。

仅在独立测试集群中演练。四个进程统一设置 GRAIN_MEMBER_TTL=4s，启动 `bin/robot -players 4 -steps 120`，约 3 秒后强制停止测试西区 World，2 秒后用原配置重新启动。观察 503、成员变化和 recovered。随后运行 `bin/robot -players 4 -steps 24`。生产配置不要直接沿用短租约，网络抖动和长 GC 暂停会增加误判概率。

本机演练使用独立 etcd、MongoDB、Redis、一个 Gate、两个 Home 与一个巡逻 NPC。10 秒租约一轮 480 次移动中有 222 次 503。4 秒租约另一轮 436 次成功、44 次 503，4 个客户端均在最后一次失败后恢复，随后一轮 96 次全部成功。两轮样本只能说明本次行为。故障后可能重新出生；进程间未实现持久化交接日志、严格一次提交或稳定位置恢复。

## 5. 综合实测与限制

2026-12-22 在同机独立进程、默认租约、每轮新测试集群下运行。此处测量真实 WebSocket 移动与订阅链路。连接心跳及纯场景基准单列于[世界文档](world.md)。

| 玩家 × 步数 | 成功移动 | 阻挡 | 跨区 | 推送 | 503 | P50 / P95 / P99 |
|---|---:|---:|---:|---:|---:|---|
| 16 × 40 | 640 | 21 | 53 | 405 | 0 | 50.3 / 69.5 / 184.4 ms |
| 48 × 50 | 2400 | 99 | 167 | 1514 | 0 | 49.9 / 72.6 / 84.1 ms |

两轮客户端失败均为 0。48 人样本中东西区合计 8056 次租约排队，拒绝为 0。一次移动可申请多区，排队次数可超过移动次数。吞吐受出生热点、分区分布、网络往返、日志和 GC 影响。未验证跨物理机吞吐、万人持续移动或长期稳定性。

## 3D 调试入口

[Godot 客户端实现与启动](client.md)说明了坐标映射、WebSocket 状态机、视野订阅和双节点验证。小世界脚本为两个 World 设置 GRAIN_SMALL_WORLD=1，未启用时仍使用原地图。

## A01 拆分前基线

在独立开发环境配置 etcd、MongoDB、Redis，先运行 `bash tools/small-world.sh`。等双 World 就绪且出生点无人后，在另一个终端运行 `bash tools/baseline.sh`。两端使用相同 GRAIN_GATE_PORT，默认 8080。客户端默认使用 WSL 下的 Windows Godot 控制台，可通过 GODOT_BIN 指向原生 Godot 4。此测试创建临时游客并写入签到和榜单，重跑前重启小世界清空空间实体。

脚本先验证跨节点移动和 Epoch，再用另一游客重复签到、读取榜单，最后并发启动两个 Godot 实例。两个 PEER OK 和 Baseline OK 表示通过。另跑 `go test -race ./apps/...`。2026-12-22 在 WSL、Go 1.27、Windows Godot 4、同机双 Home、Gate 38081、本地 etcd 和独立 MongoDB、Redis 上实测通过，往返 X 为 -100、-110、0 cm，Epoch 为 2、2、3。

## A03 至 A05 拆分与回退

2026-12-22 使用上述 A01 环境运行新版 small-world.sh 和 baseline.sh，Gate、Game、东西 World 四进程通过查档、同日重复签到、读榜、东西往返和两个 Godot 客户端互见检查。脚本只给 Game 传入 secret.toml，启动 World 与 Gate 前清除 MongoDB 和 Redis 连接环境变量。监控使用本页手动启动命令分别指定端口，新四端点未做 Grafana 联调。

回退时停止整组进程，等待旧成员租约释放，再从拆分前保存的源码快照构建配套 Gate 与双 Home，使用同版本协议，禁止混跑。确保 tools 下脚本为 LF，启动旧版 small-world.sh 后重跑 baseline.sh。已在独立目录用拆分前索引快照及新建测试数据库验证旧版本可运行，未演练生产数据回滚。此次拆分不修改存档格式。

## A06 存档兼容验证

在专用本地 MongoDB 就绪后执行以下命令。测试创建随机命名的 grain_test_ 前缀数据库并在结束时删除该测试库，需要对应权限。未设置变量时跳过 MongoDB 集成测试。

```bash
GRAIN_TEST_MONGO_URI=mongodb://127.0.0.1:37017 go test -race -count=1 -v ./apps/game/internal -run TestCharacter
```

覆盖大整数 BSON 往返、一账号两角色、跨账号拒绝、同号游客隔离、未知版本拒绝和旧读取路径恢复。测试中删除的是临时库的角色集合，实际回退无需删库。若 Game 报 MongoDB ping failed，先确认数据库已就绪再重启小世界。

## gsgen 模型生成及验证

使用 Go 1.27。go.mod 的 tool 指令和运行库依赖均锁定 gsgen 根标签 v1.3.0 对应提交 5cbf5f6c0e92。根标签没有对应的子模块版本标签，故两个模块使用 v0.0.0-20261222123440-5cbf5f6c0e92。默认无需单独安装生成器。

```bash
go tool gsgen_tools version
make model table config
go build ./apps/...
go test ./...
GRAIN_TEST_MONGO_URI=mongodb://127.0.0.1:37017 go test -race -count=1 ./apps/game/internal/...
```

平时按改动选择 make model、make table 或 make config。生成时间戳也会变化。make model 重新生成各服务 gsgen 模型并运行嵌套路径、空子模型与列表编码测试。协议文件仍使用原 protobuf 流程。升级后 Gate 读取 GetWsPath（旧 wsSubKey 已由 `gate_endpoints` 替代并移除）。

**旧数据检查** 需在升级已有数据库前按 BSON 类型检查 player.game.mailbox.mail_ids 和 mail.rewards。新版列表以数组保存。若历史数据存在数字键文档，先备份并在副本按数字下标迁移，验证元素顺序与数量后再切换。不要把缺失字段当作空文档批量覆盖。本轮只验证独立测试库和构造样本，未检查或迁移云数据库。

## A07 Auth 启动与验证

Auth 独立编译为 `bin/auth`（`make auth`），强制要求 HTTPS（TLS 1.2+），缺少 `auth.tlsCert` 或 `auth.tlsKey`（或对应 `GRAIN_AUTH_TLS_CERT` / `GRAIN_AUTH_TLS_KEY`）时拒绝启动。私有参数见 `config/secret.example.toml` 的 `[auth]` 段，支持 `GRAIN_AUTH_ADDR`（默认 `127.0.0.1:8443`）、`GRAIN_AUTH_ADMIN_TOKEN` 与 `GRAIN_AUTH_INTERNAL_TOKEN`。管理接口在未配置 `adminToken` 时返回 403。收到 `SIGINT`/`SIGTERM` 后执行 10 秒优雅停机并释放 MongoDB/Redis 连接。

```bash
go build ./apps/...
go test -race -count=1 ./apps/auth/... ./apps/shared/config/...
# 独立 Redis 限流集成验证（可选）
GRAIN_TEST_REDIS_ADDR=127.0.0.1:16379 go test -race -count=1 -v ./apps/auth/internal -run TestRedisRateLimiterIntegration
# 独立 MongoDB 账号与会话集成验证（可选）
GRAIN_TEST_MONGO_URI=mongodb://127.0.0.1:37017 go test -race -count=1 -v ./apps/auth/internal -run TestMongoStoreIntegration
```

## A08 票据与 Gate WSS 配置与验证

Auth 支持 `GRAIN_AUTH_SERVERS`（格式 `serverId=wss://host:port/ws,...`）对外公布可选项及返回 `gateUrl`，并通过 `auth.internalToken`（或 `GRAIN_AUTH_INTERNAL_TOKEN`）保护内部票据消费接口。

Gate 新增环境变量：

| 变量 | 默认值 | 说明 |
|---|---|---|
| GRAIN_GATE_TLS_CERT / GRAIN_GATE_TLS_KEY | 空 | 同时配置时启用 TLS 1.2+ WSS |
| GRAIN_AUTH_URL | 空 | Auth HTTPS 地址；配置后启用首帧票据认证并默认关闭游客入口 |
| GRAIN_AUTH_CA_CERT | 空 | 可选自定义 CA 证书，用于信任 Auth 自签/私有证书 |
| GRAIN_GATE_SERVER_ID | `config.app` | Gate 校验票据目标服所用的服务器标识 |
| GRAIN_GATE_HANDSHAKE_TIMEOUT | `5s` | 未认证连接首帧认证截止时间 |
| GRAIN_GATE_ALLOW_GUEST | 未配 Auth 时 true，配 Auth 后 false | 显式控制是否允许游客 `?token=` 连接 |

```bash
go test -race -count=1 ./apps/auth/... ./apps/gate/... ./apps/shared/authclient/...
# 独立 Redis 原子票据消费验证（可选）
GRAIN_TEST_REDIS_ADDR=127.0.0.1:16379 go test -race -count=1 -v ./apps/auth/internal -run TestRedisTicketStoreIntegration
```

## A14 Gate 直达 Avatar 路由基准与回退

Gate 默认开启 `GRAIN_GATE_DIRECT_MOVE=true`。需要回退时设置 `GRAIN_GATE_DIRECT_MOVE=false` 重启 Gate，无需更改 Game/World。

进程内编解码与分发基准（i7-10700KF，`go test -run '^$' -bench BenchmarkMoveRoutingHopComparison -benchmem -count=3 ./apps/gate/internal`，不含跨进程网络 RTT）：

| 路径 | 延迟 | 内存分配 | 分配次数 |
|---|---:|---:|---:|
| ViaPlayerToAvatar（改造前双跳封装） | ~1015 ns/op | 688 B/op | 10 allocs/op |
| DirectGateToAvatar（改造后直达） | ~451 ns/op | 384 B/op | 5 allocs/op |

## C04 至 C07 跨物理机演练、压测与热点扩缩容手册

当前已在仓库内落地以下可复跑逻辑与脚本：
- **单写者分片与故障切换**（[sharding.go](../apps/world/internal/scene/sharding.go)、[chaos_test.go](../apps/world/internal/scene/chaos_test.go)）：验证边界往返、节点退出切换、旧主写入栅栏拒绝、热点隔离迁移及失败回退（`go test -race -v ./apps/world/internal/scene -run 'TestC04|TestC07'`）。
- **跨区子弹与庄园故障演练**（[projectile_test.go](../apps/world/internal/scene/projectile_test.go)、[housing_test.go](../apps/housing/internal/housing_test.go)）：验证重试去重、不重复扣血、预留失败补偿与区域重启重建。
- **阶梯压测入口**（`bin/robot -ramp 100,500,2000,10000 -steps 60 -auth https://... -url wss://gate1/ws,wss://gate2/ws`）：逐级提升并输出 `joined/failed/unavailable/recovered/crossings/blocked` 及 `P50/P95/P99`。

**跨物理机验收步骤（待真机集群执行）**：
1. 至少两台独立物理机分别部署 `world-east` 与 `world-west`（统一 `GRAIN_MEMBER_TTL=4s`），使用共享 etcd 与多 Gate。
2. C04：运行 `bin/robot -players 64 -steps 200` 同时制造断网/杀进程，记录恢复耗时并核对 `grain_actors` 与 AOI 无幽灵实体。
3. C05：并发触发跨区子弹与跨区庄园建造期间重启西区 World，恢复后核对命中次数与 `Estate.Version` 一致。
4. C06/C07：按 `100 → 500 → 2000 → 10000` 逐级执行 `bin/robot -ramp`，记录每档规模、时长、失败数、分位延迟、CPU/RSS，演练热点分片迁移与失败回退。

## D06 发布前演练：监控告警、滚动升级与备份恢复

- **告警规则**：[alerts.yml](../deploy/monitoring/alerts.yml) 已挂载至 [prometheus.yml](../deploy/monitoring/prometheus.yml)，覆盖节点宕机（`GrainTargetDown`）、503 激增（`GrainHighUnavailableRate`）、Region 帧 P99 超过 50ms（`GrainRegionFrameSlowP99`）、租约拒绝（`GrainLeaseRejectionsSpike`）与持续限入（`GrainEntryDeniedSustained`）。
- **兼容范围与回退**：
  - 协议字段全部采用 Protobuf 增量追加，客户端 `wire.gd` 支持跳过全部 4 种未知 wire type，支持客户端/服务端小版本灰度兼容。
  - `Character` 维持 `schemaVersion=1` 与 `saveVersion` 乐观锁，旧版进程不会覆盖新版位置存档；正式配置 `config/release.toml` 固定 `gate.allowGuest=false`。
  - 高频移动直连可通过 Gate `GRAIN_GATE_DIRECT_MOVE=false` 秒级回退至 `Gate -> Player -> Avatar`。
- **滚动升级与回退顺序**：
  1. 备份 MongoDB（`mongodump --uri="$GRAIN_MONGO_URI" --out=backup_$(date +%F_%H%M)`）与 Redis RDB/AOF 快照。
  2. 升级顺序：先 `Auth`（保持 HTTPS 会话与票据兼容），再 `Game` / `Housing`，再按东/西区轮替重启 `World`（等待租约收敛与 `/readyz` 返回 204），最后轮替 `Gate`。
  3. 回退时按逆序恢复旧版同协议二进制；若需恢复数据，停写后执行 `mongorestore --drop` 并核对 `account`/`character`/`player` 集合记录数与 `saveVersion`。
- **未解决风险（待真机演练验证）**：跨物理机真实网络分区恢复耗时、万人持续压测下 GC 停顿与实际 `mongodump`/`mongorestore` RTO 尚未在多机生产拓扑实测。

## 一键启动正式多协议完整集群（WSS + TCP+TLS + KCP）

`tools/formal-world.sh` 自动在 `bin/tls/` 生成本地自签 TLS 证书（SAN 含 `127.0.0.1`、`localhost`），构建并启动全部 8 类服务端进程（Auth HTTPS、Game、东西 World 开启静态碰撞、Housing、Social、Match、Trade、Gate 同时监听 WSS `:8444`、TCP+TLS `:8445`、KCP/UDP `:8446` 并关闭游客入口），就绪后输出三协议联机命令：

| Gate / Auth 多协议与发现参数 | 默认值（`base.toml`） | 说明 |
|---|---|---|
| `GRAIN_AUTH_ADDR` / `[auth].addr` | `base`/`dev`: `127.0.0.1:8443`，`release`: `0.0.0.0:8443` | Auth HTTPS 监听地址（非敏感，配在 `base`/`dev`/`release.toml`） |
| `GRAIN_AUTH_GATE_SOURCE` / `[auth].gateSource` | `base`/`dev`: `etcd`，`release`: `static` | `etcd`：监听 etcd `/<app>/member_ext/gate_endpoints/` 发现存活 Gate 并随机分配；`static`：走 SLB/固定域名，读取 `[auth].servers` / `GRAIN_AUTH_SERVERS` |
| `GRAIN_AUTH_ETCD_PREFIX` / `[auth].etcdPrefix` | 空（默认 `/<app>/member_ext/gate_endpoints/`） | `etcd` 模式下可选自定义监听前缀 |
| `GRAIN_AUTH_SERVERS` / `[auth].servers` | 空 | `static` 模式下配置的固定入口，格式 `serverId=wss://...|tls://...|kcp://...`（多个静态 Gate 可用 `;` 分隔） |
| `GRAIN_GATE_HOST` / `[gate].host` | `base`/`dev`: `127.0.0.1`，`release`: `0.0.0.0` | Gate 本地绑定地址 |
| `GRAIN_GATE_PUBLIC_HOST` / `[gate].publicHost` | 空 | Gate 向 etcd 上报的公网/可达主机名 |
| `GRAIN_GATE_PORT` / `[gate].port` | `8080`（`formal-world.sh` 为 `8444`） | WebSocket / WSS（Web）监听端口 |
| `GRAIN_GATE_TCP_PORT` / `[gate].tcpPort` | 空（关闭；`formal-world.sh` 为 `8445`） | PC 端 TCP / TCP+TLS 监听端口（复用 `[gate].tlsCert`/`tlsKey`） |
| `GRAIN_GATE_KCP_PORT` / `[gate].kcpPort` | 空（关闭；`formal-world.sh` 为 `8446`） | 移动端 KCP/UDP 监听端口 |
| `GRAIN_GATE_KCP_MIGRATE_PORT` / `[gate].kcpMigratePort` | 空（关闭；`local-acceptance.sh` 为 `8447`） | 移动端 QUIC 风格 Wi-Fi↔5G 无感迁移 KCP/UDP 监听端口（外层 36B SessionID+HMAC 头，配合 `robot -kcp-migrate` 实测） |
| `GRAIN_GATE_KCP_KEY` / `[gate].kcpKey` | 空（明文） | KCP AES-256 预共享密钥（`base.toml` 仅作空值占位，真实密钥仅由 `secret.toml` 或环境变量注入） |
| `GRAIN_GATE_KCP_FEC` / `[gate].kcpFec` | `0,0` | 可选 Reed-Solomon FEC 分片参数 `data,parity`（如 `10,3`） |
| `GRAIN_GATE_STATS_INTERVAL` / `[gate].statsInterval` | `30s` | Gate 定时日志输出总连接数及 `ws`/`tcp`/`kcp` 各自连接数的周期 |

所有配置键均先在 `config/base.toml` 中声明（敏感凭据与私有拓扑在 `base.toml` 中保持空字符串 `""` 占位），再由 `dev.toml`/`release.toml` 覆盖非敏感差异、`secret.toml`/环境变量注入凭据。`GET /v1/servers` 仅公开区服元数据（不含地址）；客户端在 `POST /v1/tickets` 提交 `{"serverId":"...","transport":"ws|tcp|kcp"}` 获取唯一绑定的 `endpoint`。

```bash
# 一键启动本地基础设施（etcd + MongoDB + Redis）
docker compose -f deploy/dev-deps/compose.yaml up -d

# 一键启动 9 类正式多协议服务（含 GM & Ops 控制台 http://127.0.0.1:8450/）
bash tools/formal-world.sh

# 一键端到端多协议验收（/v1/servers 零泄漏、WSS/TCP+TLS/KCP 跨区与后台健康检查）
bash tools/formal-baseline.sh

# 一键单机 9 进程全项实盘验收（多协议基线 + 多主城 + C04 强杀 World-East RTO + C06 阶梯压测 + D06 探针/指标/告警）
bash tools/local-acceptance.sh

# Robot 分别测试三种接入协议与 KCP 无感迁移（自动从 Auth 读取对应端点）
go run ./apps/robot -auth https://127.0.0.1:8443 -auth-ca bin/tls/dev.crt -transport ws
go run ./apps/robot -auth https://127.0.0.1:8443 -auth-ca bin/tls/dev.crt -transport tcp
GRAIN_GATE_KCP_KEY=<your-kcp-key> go run ./apps/robot -auth https://127.0.0.1:8443 -auth-ca bin/tls/dev.crt -transport kcp
GRAIN_GATE_KCP_KEY=<your-kcp-key> go run ./apps/robot -kcp-migrate -kcp-addr 127.0.0.1:8447
```

### VS Code 调试入口

[.vscode/launch.json](../.vscode/launch.json) 提供全部服务的 Go 调试配置（`auth`、`game`、`world-east/west`、`gate` 正式多协议/游客、`housing`、`social`、`match`、`trade`、`admin`、`robot` TCP/WSS）及三个组合：`Formal Full Cluster (All 9 Servers)`、`Core Formal Cluster (Auth+Game+World+Gate)`、`Guest Small World`。每个服务启动前执行 [tasks.json](../.vscode/tasks.json) 的 `ensure-dev-tls`，缺失时生成 `bin/tls/dev.crt`/`dev.key`。正式配置会读取 `config/secret.toml`，GM/Ops 令牌与 KCP 密钥需写入该文件或环境变量。`tasks.json` 另提供 Windows Godot 4.8 客户端（TCP+TLS / WSS / 编辑器，默认路径 `/mnt/d/apps/Godot/godot.exe`）、Vue 后台 `npm run dev` 与 `formal-world.sh` 任务（命令面板 → Tasks: Run Task）。

### GM 管理后台与 Ops 运维后台参数与前端构建

前端工程位于 `web/admin`（Vue 3 + TypeScript + Vite + Element Plus），打包输出至 `apps/admin/internal/ui/dist` 由 Go `embed` 静态托管：

```bash
# 重新构建 Vue 3 后台生产产物并编译 bin/admin
make admin-ui && make admin

# 或前端本地热重载开发（自动将 /api 代理到 127.0.0.1:8450）
cd web/admin && npm run dev
```

| 配置项（`base.toml` `[admin]`） | 环境变量 | 说明 |
|---|---|---|
| `addr` (`127.0.0.1:8450`) | `GRAIN_ADMIN_ADDR` | Web 控制台与 API 监听地址 |
| `authUrl` (`https://127.0.0.1:8443`) | `GRAIN_ADMIN_AUTH_URL` | Auth HTTPS 管理接口地址 |
| `authCaCert` | `GRAIN_ADMIN_AUTH_CA_CERT` | 信任 Auth 自签/私有证书的 CA 路径 |
| `bootstrapUsername`（`secret.toml` 注入） | `GRAIN_ADMIN_BOOTSTRAP_USERNAME` | 冷启动初始超管用户名（仅在 MongoDB `admin_users` 为空时生效一次，绝不覆盖已有账号） |
| `bootstrapPassword`（`secret.toml` 注入） | `GRAIN_ADMIN_BOOTSTRAP_PASSWORD` | 冷启动初始超管密码（≥10 位且含 3 类字符，首次登录强制改密） |
| `sessionSecret`（`secret.toml` 注入） | `GRAIN_ADMIN_SESSION_SECRET` | 会话 Cookie HMAC-SHA256 签名密钥 |
| `sessionIdleTTL` (`30m`) | `GRAIN_ADMIN_SESSION_IDLE_TTL` | Redis 管理员会话空闲过期时间 |
| `sessionMaxTTL` (`8h`) | `GRAIN_ADMIN_SESSION_MAX_TTL` | Redis 管理员会话最大存活时间 |
| `requireMfa` (`false`，`release.toml` 为 `true`) | `GRAIN_ADMIN_REQUIRE_MFA` | 是否强制所有人工管理员绑定 RFC 6238 TOTP 双因素认证 |
| `approvalGoldThreshold` (`10000`) | `GRAIN_ADMIN_APPROVAL_GOLD_THRESHOLD` | 单次金币变更/附件邮件进入 Maker-Checker 双人审批的阈值 |
| `metricsTargets` | `GRAIN_ADMIN_METRICS_TARGETS` | 逗号分隔的节点 `/metrics` 地址供运维面板聚合 |

**Break-Glass 宿主机应急恢复**（当所有超管误锁死或丢失 MFA 时，从宿主机特权命令行恢复，不暴露 HTTP 后门）：

```bash
GRAIN_ADMIN_RESET_PASSWORD='NewStrong#Password2026' \
./bin/admin -c config/base.toml -c config/dev.toml -c config/secret.toml --reset-superadmin superadmin
```

```bash
# 全仓库构建与竞态验证（需本地 etcd + Redis + MongoDB，CI 已自动拉起）
go build ./apps/...
GRAIN_TEST_ETCD_ENDPOINTS=127.0.0.1:2379 GRAIN_TEST_REDIS_ADDR=127.0.0.1:16379 GRAIN_TEST_MONGO_URI=mongodb://127.0.0.1:27017 go test -race -count=1 ./apps/... ./tools/rpcgen/...
```

## I10 生产容器化部署、K8s 清单与 TLS 零停机热轮转

- **多阶段容器构建**：[deploy/docker/Dockerfile](../deploy/docker/Dockerfile) 支持通过 `--build-arg SERVICE=<name>` 为全部 9 类服务构建非 root（`uid=10001`）最小化生产镜像，不含任何 `secret.toml` 或私钥；`SERVICE=admin` 时自动执行前端多阶段构建。
- **Kubernetes 编排与探针**：[deploy/k8s/README.md](../deploy/k8s/README.md) 说明如何填充 [namespace-config.yaml](../deploy/k8s/namespace-config.yaml) 中的外部凭据 Secret 并部署 [services.yaml](../deploy/k8s/services.yaml)（全服务 `/healthz` + `/readyz`、`PodDisruptionBudget`、`terminationGracePeriodSeconds: 45`、JSON stdout 日志及多 `GRAIN_WORLD_ID`）。
- **TLS 证书热轮转**：Auth、Admin 与 Gate（WSS / TCP+TLS）均已接入无锁 `security.CertReloader`（每 30 秒按内容 SHA-256 哈希检测证书/私钥变更并原子切换），cert-manager 或运维更新 K8s TLS Secret 后无需重启服务即可无感生效；若文件损坏或写入中断则自动沿用旧有效证书并打错误日志。
- **CI 质量门禁**：[.github/workflows/ci.yml](../.github/workflows/ci.yml) 在每次提交自动验证 `web/admin` 前端构建、`make model`/`make config`/`make table` 生成物零漂移（忽略 `// generate time:` 注释行）、`go build`/`go vet` 及带 `etcd` + `Redis` + `MongoDB` 的全量 `-race` 测试。

## 线上 Bug 不停服修复与滚动替换流程

线上排障与修复遵循 **“先止血 → 后定位 → 再修复发布 → 最后修数据与复盘”** 四步闭环。以下结论中，机制说明基于当前仓库代码（`grain v1.4.1`、`apps/game`、`apps/world`、`apps/gate`、`apps/admin`），多物理机大规模生产流量下的实际切流抖动仍需在真机集群（C04–C07/D06）现场实测校准。

### 1. 第一时间止血（按故障半径分级响应）

未止血前不要在故障持续扩散的情况下埋头排查，优先使用最低成本的零停服手段控制爆炸半径：

| 故障类型 | 首选止血手段 | 项目对应机制 |
|---|---|---|
| **单功能 / 单接口漏洞或崩溃**（如刷道具/金币、特定协议异常） | **秒级热熔断单个 RPC**（零停服） | Admin 后台 `POST /api/ops/runtime-config` 下发 `disabled_rpc_ids`，Gate 无锁即时拦截并返回 `503`，其他玩法不受影响 |
| **策划配表 / 数值 / 掉落 / 敏感词错误** | **不停服集群热更配表** | 修正 `table/*.xlsx`（必要时 `make table` 检查），经 `POST /api/ops/tables/reload` 校验 SHA-256 摘要并广播，经 `GET /api/ops/tables/versions` 确认全节点版本 ACK 一致 |
| **热点拥挤 / Gate 直连路由异常** | **热调运行参数 / 开关回退** | 热调 `OpsRuntimeConfig`（`cellCap`/`safeCap`/`allowGuest`）；若 Gate 直连 `Avatar` 异常，可设 `GRAIN_GATE_DIRECT_MOVE=false` 重启 Gate 秒级退回 `Gate -> Player -> Avatar` |
| **刚发版引入严重 Bug** | **按逆序回滚上一稳定镜像** | 先核查新版是否升级了 `Character.schemaVersion`（高版本文档会被老二进制 Fail-Closed 拒载）；未升 schema 可直接逆序回滚 |
| **全服恶性刷物 / 数据持续污染 / 崩溃循环** | **切维护态 + 全服优雅清场** | 经 Admin 后台（Maker-Checker 双人审批）切目标服至 `maintenance` 并触发全服清场，立即阻断脏写扩散 |

### 2. 精准定位与现场留存（不盲目重启）

1. **指标与告警定位**：优先核对 Prometheus / Grafana 核心指标（`grain_rpc_requests_total`、`grain_rpc_duration_seconds`、`grain_player_save_total` 乐观锁冲突/错误、`grain_unavailable_total`、`grain_frame_seconds`）与 [alerts.yml](../deploy/monitoring/alerts.yml)。
2. **动态提日志级别 + `TraceID` 串链路**：免重启经 `POST /api/ops/runtime-config` 将目标服务的 `logLevel` 临时切至 `debug`（排障结束立即切回 `info`），通过 W3C `TraceID`（[traceid.go](../apps/shared/traceid/traceid.go)）串联 `Gate -> Game -> World/外围服务 -> DB` 全链路日志。
3. **抓性能与阻塞现场**：遇 CPU 飙高、卡帧、内存暴涨或 Actor 邮箱阻塞时，先经内网管理口 `GRAIN_METRICS_ADDR` 抓取 `/debug/pprof/{profile,heap,goroutine?debug=2}` 留存现场，再执行重启或驱逐。
4. **资产流水定影响面**：若涉及物品/货币异常，检索独立轮转 JSONL 流水（[eventlog.go](../apps/shared/eventlog/eventlog.go) 的 `item.log`、`currency.log`、`audit.log`），按 `txId`、`before`/`after`/`delta` 与 `traceId` 拉出精确受影响角色清单。

### 3. 基于 Grain 的“启新停老”滚动替换机制与现状边界

Go 进程不支持函数级热补丁，代码类 Bug 的不停服修复依靠 **“先启动新版 Node 加入集群，再优雅停止（`SIGTERM`）老版 Node”**。底层 `grain v1.4.1` 通过以下三道机制协同工作：
- **Rendezvous 哈希自动迁出**：新 Node 加入 etcd 成员表后，老 Node 触发 `clusterMemberChanged()`，对哈希归属已切往新 Node 的集群 Actor 自动发 `Poison` 优雅迁出；
- **`PreStop()` 自动落盘**：老 Node 上被迁出或停机的 Actor 执行 `PreStop()`（如 `PlayerActor` 执行 `SaveAll` 全量兜底存盘）并释放 etcd 激活锁；
- **etcd 唯一激活锁防双活**：新 Node 激活同一 Actor 时抢占 etcd 单激活锁（带指数退避重试，等老 Node 释放完成后再启动），杜绝新老节点双活脑裂。

不同服务采用“启新停老”时的实际不停服能力与玩家体感如下：

| 服务类型 | 启新停老是否可无感不停服 | 实际过程与限制 |
|---|---|---|
| **`Auth` / `Admin`** | **✅ 完全无感（零中断）** | 无状态服务（会话在 Redis、账号在 MongoDB），标准蓝绿/滚动替换即可。 |
| **`Game`（`PlayerActor`）**、`Housing` / `Social` / `Match` / `Trade` | **✅ 基本无感（不断线、不丢档）** | 老 `PlayerActor` 自动 `Poison` + `SaveAll` 落盘，新 Node 懒加载 MongoDB 恢复；新 `PlayerActor` 初始 `sessionConnGen == 0`（[player_impl.go](../apps/game/internal/player_impl.go)），在线玩家后续 `CharacterRPC` 可直接续上不断线。迁出交接的几十～几百毫秒内，恰好发起的写请求可能收到一次短暂 `503`（重点一次即可；读请求与 `PlayerPrepare` 已带重试）。 |
| **`Gate`** | **🟡 短暂自动无感重连** | TCP/WSS/KCP 长连接绑死在老 Gate Socket 上。先启新 Gate 注册 etcd 接新流量，再 `SIGTERM` 老 Gate 执行 `Drain()`（`/readyz` 变 `503` → 摘除 `gate_endpoints` → 广播切线重连提示 → 最多等 `10s` 待在途 RPC 完成后断连），客户端在 `30s` 重连宽限期内静默重连新 Gate 回原位，无需重登。 |
| **`World`（`Region` / `Avatar` / `CombatActor`）** | **✅ 支持零停服热移交（需启用 `meshSlot`）** | **Dynamic Server Meshing 模式（生产推荐）**：为每个 `World` 节点配置唯一 `[world].meshSlot`（`GRAIN_WORLD_MESH_SLOT=slot-v1/slot-v2`），每个槽位独占托管 Kind，启动新版 `slot-v2` 时对老 `slot-v1` **零哈希抖动**；随后经 Admin Ops 调用 `POST /api/ops/mesh/drain`（`fromSlotId=slot-v1`, `toSlotId=slot-v2`），由 `MeshController` 将 `slot-v1` 上的全部 `Region` 与 `CombatActor`（含实体位置/血量/Buff/冷却/NPC 复活定时器/副本实例）经 `Freeze/Export → Import → Cutover → Commit` 无损热移交至 `slot-v2`（切流瞬间 `errMeshRedirect` 毫秒级透明重路由、失败自动 `Abort` 回滚），迁空后再对 `slot-v1` 发 `SIGTERM` 下线——全程**玩家不断线、不瞬移、战斗不重置**。*(未配置 `meshSlot` 的传统东西区静态模式仍按原轮替重启，允许 1–3s 场景重建抖动。)* |

**World 槽位零停服热替换标准步骤（E02）**：

```bash
# 1. 启动新版 World 节点（指定新 meshSlot，不影响正在服务的 slot-v1）
GRAIN_WORLD_ID=s1 GRAIN_WORLD_MESH_SLOT=slot-v2 bin/world -c config/base.toml -c config/release.toml

# 2. 通过 Admin Ops 确认 slot-v2 已注册进活跃槽位列表
# GET /api/ops/mesh/topology?worldId=s1

# 3. 一键热移交排空老槽位（全量 Region + CombatActor 无损迁至 slot-v2）
# POST /api/ops/mesh/drain  {"worldId":"s1","fromSlotId":"slot-v1","toSlotId":"slot-v2","reason":"hotfix"}

# 4. 确认响应 migrated_cells / combat_migrated 完成且指标平稳后，对老 World 进程发送 SIGTERM 优雅下线
```

> 热点区域动态扩容/缩容同理可经 `POST /api/ops/mesh/split` 与 `POST /api/ops/mesh/merge` 在线执行；主城负载与卫星城镇溢出态可通过 `GET /api/ops/cities/status?worldId=s1` 实时观测。也可在 Vue 3 Admin 后台 **「Ops 运维控制 → 动态网格与主城热替换」** 与 **「区服维护与热调控」** 页面直接可视化操作（含 RPC 熔断、动态日志级别与集群配表热更 ACK），或使用一键双槽位验收脚本：
> ```bash
> # 交互模式：启动双槽位 World(slot-v1/slot-v2) + Admin + Gate，配合 Godot (F3 观察节点、T 键多主城传送) 与 Admin UI 实测零停服热替换
> MESH_KEEP_RUNNING=1 bash tools/mesh-hot-upgrade.sh
>
> # 自动化验收模式（Robot 多主城传送验收 + 持续移动期间经 Scoped API Key 自动排空 slot-v1 并停老进程）
> GRAIN_ADMIN_API_KEY=<ops_api_key> bash tools/mesh-hot-upgrade.sh
> ```

### 4. `PlayerActor` 与 `World` 侧 Actor 专项异常处理

- **`PlayerActor` 异常**：
  - **单 RPC / 事件监听器异常**：`EventBus` 已做单监听器 panic 隔离与深度守卫（默认 8）；立即经 `disabled_rpc_ids` 热熔断问题 RPC。
  - **普通 DB 失败**：保留 `gsgen` 脏标记，`onTick`（5–8s）自动重试；高价值资产 RPC 同步报错返回。
  - **乐观锁冲突（`errSaveVersionConflict`）**：说明当前内存 `saveVersion` 已过时，必须**立即 GM 踢下线触发 `Poison` 销毁当前 Actor**，让玩家重连从 MongoDB 重新载入最新权威档。
  - **`onTick` 未预期 panic / 内存态疑似写坏**：[player_life.go](../apps/game/internal/player_life.go) 捕获模块 `OnTickFun` 未预期 panic 后会自动调用 `EvictDiscardMemory("tick_panic_discard")`——立即将 `discardOnStop=true`、通过 `SessionKick` 踢下线并发送 `Poison` 销毁当前 `PlayerActor`，`PreStop()` 识别 `discardOnStop` 后严格**跳过 `SaveAll`** 防止损坏内存覆盖 MongoDB 权威档；同时 GM 可在 Admin 后台（`POST /api/gm/characters/{id}/evict-discard` → `AdminActionEvictDiscardMemory`）对疑似内存异常的在线角色手动执行同款“抛弃内存强踢回档”。
  - **单角色邮箱卡死 / `Game` 进程崩溃**：先抓 `pprof/goroutine`；节点崩溃后由 etcd 租约摘除并在健康 `Game` 节点按需重建（高价值资产与两阶段领奖零丢失，常规坐标最多丢一个 5–8s 存盘窗口）。
- **`World` 侧 Actor 异常**：
  - **`AvatarActor`**：重建后 `NeedsResync()` 自动向 `PlayerActor` 拉取 `AttrPullRequest` 全量快照，`connGen` 拦截旧连接污染；卡点时踢下线重进即可由 `SafeSpawnPoint` 恢复或回退安全点。
  - **`RegionActor`**：租约 4s 自动过期、排队 500ms 超时 / 128 上限防死锁，`PreStop()` 统一回 `errBusy`；热点卡帧先热降 `cellCap`/`safeCap` 限入，逻辑异常抓 `pprof` 后轮替重启对应侧 `World`。
  - **`CombatActor`**：不含持久化资产；单技能漏洞热熔断 `CastSkill`，战斗状态损坏直接重启该 `World` 重建 `combat.Engine`。

### 5. Hotfix 发布红线、数据修复与复盘

1. **Hotfix 验证与滚动发布红线**：
   - 从线上发布 tag 切出 `hotfix/*`，先补稳定复现测试（修前必挂、修后必过）；改动模型/协议/配表必须执行 `make model` / `make proto` / `make table` 并通过 `go build ./apps/...`、`go vet ./apps/...` 与 `go test -race -count=1 ./apps/... ./tools/rpcgen/...`。
   - **新老版本共存期双向兼容**：Protobuf 只允许增量追加字段；破坏性文档结构变更必须拆两版发布或通过 [migration](architecture.md#i07-集群级配表热更中心与文档-schema-惰性在线迁移链) 惰性迁移。
   - **严禁 `kill -9`，必须用 `SIGTERM` 优雅停机**（匹配 K8s `terminationGracePeriodSeconds: 45` 与 `GRAIN_SHUTDOWN_TIMEOUT=30s`），确保 `Drain()` 与 `PlayerActor.PreStop()` 的 `SaveAll` 完整执行并即时释放 etcd 锁。
   - **按序分批滚**：先 `Auth` → 再 `Game`/`Housing`/`Social`/`Match`/`Trade` → 再分批轮替 `World` → 最后轮替 `Gate`；每批确认 `/readyz` 返回 `204` 且监控平稳后再推进下一批。
2. **受损数据安全修复红线**：
   - **严禁直接手工修改在线玩家的 MongoDB 角色文档**（会被 `PlayerActor` 内存刷盘覆盖或引发 `saveVersion` 乐观锁冲突）。
   - 定向补发/追回统一经 Admin GM 后台（高危走 Maker-Checker 双人审批）并强制传 `idempotencyKey`：离线正向发奖自动走 `offline_inbox` 或系统邮件（零激活 `PlayerActor`）；扣款/回收经 `AdminActor -> PlayerAdminOp` 串行处理；全服补偿走全服广播邮件（按 `serverId` 与 `createdAt` 窗口过滤防小号薅羊毛）。
   - 仅灾难级全库损坏走云端 MongoDB PITR 回档，回档后按需清理 Redis 派生票据/会话并重建 `arank` 榜单。
3. **解封盯盘与复盘**：
   - 逐步解除 `disabled_rpc_ids` 或退出 `maintenance`，用内部账号回归故障路径后持续观察监控 15–30 分钟（关注 503、`grain_player_save_total`、RPC P99、`eventlog` 流水）。
   - 将 Hotfix 合回主干，补齐回归单测与缺失告警规则，记录时间线与根因复盘。
