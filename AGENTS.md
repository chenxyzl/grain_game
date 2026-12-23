# 仓库协作规则

## 新会话接手与继续开发

1. 新会话先阅读本文件（AGENTS.md）和 docs/handoff.md，了解项目现状、开发规范和验证方式。
2. 开发前阅读 docs/roadmap.md 和 docs/server-design.md。用户指定的任务优先。用户只说“继续”或“继续开发”时，按清单优先级和依赖关系，从最高优先级中第一个具备执行条件的未完成任务继续，无需用户重复交接说明。
3. 每完成一个任务立即同步更新文档，再推进下一项。进度以 docs/roadmap.md 为准。

## 文档与实现同步

交接入口、开发流程或验证方式变化时同步更新 docs/handoff.md。每实现一项就在同一批改动中更新清单状态、追加实施履历（日期、编号、改动、文档链接、验证结果及遗留问题），并同步对应专题文档。未列出的功能先补任务，未验收不得标为已完成。不要等整阶段结束才补记。

每次修改代码时检查 README.md、docs/architecture.md、docs/world.md、docs/operations.md 和 docs/client.md。只要实现、接口、行为、配置、依赖、部署或验证方法发生改变，就在同一批改动里更新对应文档。新增模块需说明职责、状态所有权、调用链、正常流程、异常处理、配置、测试和限制。新增文档从 README 链接。提交前核对命令、字段及默认值，说明哪些结论来自实测，哪些尚未验证。纯格式调整可不改文档。

持久化业务模型优先使用 gsgen。修改 *.model.go 后执行 make model，不手改 *.model.gen.go 和 *.model.bson.go。新增模型目录要接入 Makefile，确认嵌套脏标记和空子模型序列化。读取后清脏，写入失败保留变更，条件更新覆盖并发测试。凭据不得进入生成的 String 或 JSON。

修改协议先改 proto/file，再用 protoc 生成 proto/gen，勿手改生成文件。按变更范围运行测试和竞态检查。压测记录环境、负载模型、失败数和分位数，区分连接、场景模拟和端到端负载。禁止将真实凭据、私有配置或含凭据的日志提交到仓库。

## 配置分层规范

所有需要配置的项都必须先在 `config/base.toml` 中声明键与安全默认值，防止多环境维护时漏字段。敏感凭据、密钥、私有连接串与证书私钥路径在 `config/base.toml` 中一律留空字符串 `""` 仅作字段占位，严禁写入真实值；非敏感环境差异在 `config/dev.toml`、`config/release.toml` 分别覆盖；真实凭据与私有拓扑仅通过未入库的 `config/secret.toml`（参照 `config/secret.example.toml`）或环境变量注入，且凭据不得进入 `config.Get()`、`String()` 或日志。

<!-- CODEGRAPH_START -->
## CodeGraph

仓库根目录存在 .codegraph/ 时，定位或理解代码先调用 codegraph_explore 或 codegraph explore，再使用 grep、find 或直接读文件。没有该目录时跳过 CodeGraph，不自行建索引。
<!-- CODEGRAPH_END -->
