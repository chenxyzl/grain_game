# 仓库协作规则

## 新会话接手与继续开发

1. 新会话先阅读本文件（AGENTS.md）和 docs/handoff.md，了解项目现状、开发规范和验证方式。
2. 开发前阅读 docs/roadmap.md 和 docs/server-design.md。用户指定的任务优先。用户只说“继续”或“继续开发”时，按清单优先级和依赖关系，从最高优先级中第一个具备执行条件的未完成任务继续，无需用户重复交接说明。
3. 每完成一个任务立即同步更新文档，再推进下一项。进度以 docs/roadmap.md 为准。
4. **未发布阶段不保留历史兼容包袱**：项目当前尚未发布，重构、抽离公共包或命名演进时**无需考虑向后兼容**；直接改为职责最清晰、代码最简洁的实现，彻底删除过渡适配层、冗余兼容壳与过时命名，不要为了兼容旧代码或旧测试而保留历史包袱。
5. **未发布阶段直接追求最优解，不做“最小闭环/凑合过渡”**：项目尚未发布，设计方案、排查问题与实施功能时**不要以“最小改动/最小闭环/先临时凑合以后再改”为原则妥协架构质量**；应直接从生产级长期最优解出发，给出边界清晰、职责纯粹、一步到位的设计与实现，避免引入后续必然返工的半成品或技术债。
6. **禁止出现魔法数字与魔法字符串**：除明确的零值/空值/边界比较（如 `<= 0`、`== 0`、`== ""`、步进 `1`、`len(...) == 0` 等）外，严禁在业务逻辑、配表加载、校验或协议处理中直接散落未命名的数字或魔法字符串（如状态码、枚举值、过期类型、号段步长、表头行号、效果标识、事件名、成就 ID、分隔符、字段标签名等）；一律抽离为语义清晰的命名常量或强类型枚举并保持单一数据源复用。

## 文档与实现同步

交接入口、开发流程或验证方式变化时同步更新 docs/handoff.md。每实现一项就在同一批改动中更新清单状态、追加实施履历（日期、编号、改动、文档链接、验证结果及遗留问题），并同步对应专题文档。未列出的功能先补任务，未验收不得标为已完成。不要等整阶段结束才补记。

每次修改代码时检查 README.md、docs/architecture.md、docs/world.md、docs/operations.md 和 docs/client.md。只要实现、接口、行为、配置、依赖、部署或验证方法发生改变，就在同一批改动里更新对应文档。新增模块需说明职责、状态所有权、调用链、正常流程、异常处理、配置、测试和限制。新增文档从 README 链接。提交前核对命令、字段及默认值，说明哪些结论来自实测，哪些尚未验证。纯格式调整可不改文档。

持久化业务模型优先使用 gsgen。修改 *.model.go 后执行 make model，不手改 *.model.gen.go 和 *.model.bson.go。新增模型目录要接入 Makefile，确认嵌套脏标记和空子模型序列化。读取后清脏，写入失败保留变更，条件更新覆盖并发测试。凭据不得进入生成的 String 或 JSON。

修改协议先改 proto/file，再用 protoc 生成 proto/gen，勿手改生成文件。按变更范围运行测试和竞态检查。压测记录环境、负载模型、失败数和分位数，区分连接、场景模拟和端到端负载。禁止将真实凭据、私有配置或含凭据的日志提交到仓库。

## Actor 边界与测试原则

严禁为了迁就单元测试而扭曲、污染或劣化合理的业务架构：

1. **Actor 私有状态默认无锁**：归属单一 Actor 的私有状态与领域模块（如 `PlayerActor` 独占的缓存、背包、装备、钱包、任务、坐骑、成就、属性同步器等）仅由所属 Actor 串行读写，不得为了在无 Actor 单测里多 goroutine 直接并发调用而硬加 `sync.Mutex`，也不得为了测试而在业务代码里塞旁路开关或全局共享可变状态表。
2. **跨 Actor 仅通过消息协作**：禁止一个 Actor 直接读写另一个 Actor 的内存状态或持久化记录，所有跨实体交互必须经消息路由唤醒目标 Actor 串行处理。
3. **测试适应真实架构**：验证单角色幂等性、重复提交、资产守恒与状态机边界时，按 Actor 单线程串行模型或通过 Actor 邮箱投递消息进行测试；真正的并发竞争测试只用于存在多线程/多节点并发的存储层（如 MongoDB 条件更新、Redis 原子脚本）或网络接入层。
4. **最小化进程级共享锁**：仅跨 Actor 共享的基础设施（连接池、只读配置表）按需使用并发同步原语；共享业务状态优先收敛为专职 Actor 或由 Actor 定时器驱动，避免后台野 goroutine 与全局大锁。
5. **严禁为了 test/mock 污染生产业务代码**：
   - **物理隔离存放**：仅用于测试的内存替身与桩实现（如 `Memory*Store`、`MemoryRateLimiter`、`MemoryTicketStore`、`Stub*` 等）严禁写在生产业务源文件中；无循环依赖时统一放入独立 `internal/mock/` 目录，依赖同包未导出类型时统一放入同包 `mock_*_test.go`，确保不编译进任何生产二进制。
   - **禁止生产路径兜底注入 Mock**：生产构造函数（如 `NewService`、`NewMailService`、`NewGameplayHub` 等）不得在依赖为 `nil` 时静默回退为内存 Mock；缺依赖应显式报错或由调用方（测试代码）主动传入 Mock。
   - **禁止测试分支反向侵入业务**：不得为了方便单测而在生产代码里增加测试专用旁路分支、降级全局状态、假锁或无意义的导出钩子；测试必须通过既有业务接口与真实 Actor 边界完成验证。
6. **Actor 分级模块化与 `IPlayerModule` 约束**（详见 `docs/server-design.md`）：
   - **`PlayerActor` 必须采用 `giface.BaseEntity + iface/impl` 插件化模块化设计**：后续新增任何单角色玩法系统（如技能、时装、商城、活动、好友缓存等），必须先在 `apps/game/internal/iface/` 定义模块接口（继承 `IPlayerModule`），再在 `apps/game/internal/impl/<module>/` 提供无锁实现并在 `NewPlayer()` 注册；禁止再向 `apps/game/internal/` 根包平铺新的角色状态 struct 或引入角色运行态中间拷贝层。
   - **强类型子模型自动绑定与空模型支持**：`Character` 顶层仅保留索引/乐观锁元数据，各持久化模块的数据拆分为独占 `gsgen` 子模型（`CharBase`/`CharBag`/`CharEquip`/`CharWallet`/`CharQuests`/`CharMounts`/`CharAchievements` 等）。所有角色模块统一嵌入 `iface.BasePlayerModule[M]`：有持久化数据的模块传入归属子模型（如 `BasePlayerModule[model.CharBag]`），无持久化数据的纯内存模块传入空模型 `iface.NoModel`（或 `struct{}`）。由启动期反射扫描表 + `Player.RegisterModule` 强校验（Fail-Fast）并在 `BindCharacter` 时自动绑定子模型与初始化容器（`EnsureContainers`）；模块运行期通过 `m.Data()` 零反射直接读写归属子模型（`IPlayer` 不暴露根 `*model.Character`，对空模型调用 `Data()` 立即 panic）。
   - **数据独占修改红线（Code Review 强制约束）**：**只有模块自己可以修改自己归属的子模型数据**，禁止一切形式的跨模块/跨层直接篡改：
     1. **禁止泄漏可变子模型指针**：`apps/game/internal/iface/` 中的任何业务接口（`IBag`、`IWallet` 等）**严禁**暴露 `Data()` 或将 `*player_model.CharXxx`、`*gsmodel.DMap` 等可变模型指针作为返回值或参数传递，对外仅返回不可变值对象或标量；
     2. **禁止越权直写子模型**：除 `CharacterStore` 存储层创角/持久化落盘外，任何调用方（包括 `apps/game/internal` 根包的 `player_impl.go`、`gameplay_dispatch.go`、`admin_actor.go` 以及其他同级模块）都**严禁**绕过归属模块直接调用 `ch.GetXxx().SetYyy(...)` 或类型断言具体实现调用 `mod.Data()`；跨模块协作一律经 `giface.GetMust[iface.IXxx](m.GetEntity())` 调用业务接口，严禁实现包之间互相 import；
     3. **只读离线查询例外**：`AccountActor` 选角列表、`AdminHandler` 批量离线查询等无活跃 `PlayerActor` 的只读快照场景仅允许读取 `*model.Character` 子模型的 getter，严禁调用任何 setter。
   - **遵守生命周期契约，禁止冗余 `ensureInit()`**：`BaseEntity` 保证所有模块在进入业务方法前已依次完成 `OnInit()` -> `OnStarted()`，绑定角色文档后完成 `OnLoad(isNew bool)`；容器与只读配置初始化集中在 `OnInit()` / `OnLoad()`，严禁在每个业务方法里重复写 `ensureInit()` 防御代码。
   - **其他 Actor 保持适度简洁**：World 高频模拟（`Region`/`Avatar`/`NPC`）和 `Housing/Estate` 用强类型 struct 组合即可；Gate/Account/Admin/Match/Trade/Social 等职责单一的轻量 Actor 不得为了形式统一强拆 `iface/impl`。

## 配置分层规范

所有需要配置的项都必须先在 `config/base.toml` 中声明键与安全默认值，防止多环境维护时漏字段。敏感凭据、密钥、私有连接串与证书私钥路径在 `config/base.toml` 中一律留空字符串 `""` 仅作字段占位，严禁写入真实值；非敏感环境差异在 `config/dev.toml`、`config/release.toml` 分别覆盖；真实凭据与私有拓扑仅通过未入库的 `config/secret.toml`（参照 `config/secret.example.toml`）或环境变量注入，且凭据不得进入 `config.Get()`、`String()` 或日志。

<!-- CODEGRAPH_START -->
## CodeGraph

仓库根目录存在 .codegraph/ 时，定位或理解代码先调用 codegraph_explore 或 codegraph explore，再使用 grep、find 或直接读文件。没有该目录时跳过 CodeGraph，不自行建索引。
<!-- CODEGRAPH_END -->
