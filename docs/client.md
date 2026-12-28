# Godot 4 + GDScript 客户端

客户端默认直接进入**正式账号登录界面**，所有默认连接配置集中在 [client/config.gd](../client/config.gd)（包含 `DEFAULT_AUTH_URL`、`AUTH_SERVERS` 预设下拉列表、`DEFAULT_TRANSPORT` 与 `DEFAULT_INSECURE_TLS`）；登录界面自动渲染 `AUTH_SERVERS` 下拉列表，并支持手动输入自定义登录服地址、切换 `TCP+TLS / WSS` 与证书校验开关。若需走开发游客模式，可传入 `--guest` 或 `--url=ws://...`。详见[登录与授权流程](server-design.md#登录与授权流程)。

### 正式登录参数与界面

直接运行客户端（无需额外启动参数）即可弹出登录/选服/选角覆盖层：
- **登录服下拉选择 & 手动输入**：内置 `https://127.0.0.1:8443`、`https://localhost:8443` 与「自定义地址」，也可在下方输入框直接输入任意 `https://...` 地址。
- **协议与证书选项**：可在界面切换 `TCP+TLS (PC推荐)` / `WSS (WebSocket)` 以及「允许自签证书」（公网正式证书取消勾选或传 `--strict-tls`）。
- 所有 HTTP 与协议错误均在红色提示栏展示，密码框开启 `secret = true` 且不会写入 URL。自动联调可附加 `--auth=... --user=... --pass=... --server=... --char=...`。

### PC 端 TCP+TLS 与 Web 端 WSS 传输切换

`client/network.gd` 支持按需请求传输协议，并配合 Auth 的最小暴露面票据机制：
- `GET /v1/servers` 仅拉取区服状态与支持的协议标签（不含网关地址）；选服请求 `POST /v1/tickets` 时提交客户端期望的 `transport`（`ws` 或 `tcp`），仅获取 Auth 分配的单一 `endpoint` 并按返回的 `transport` 建连（若服务端降级为 `ws` 会自动跟随）。
- **WSS（默认 / Web 导出强制）**：使用 `WebSocketPeer` 连接 Auth 分配的 WSS `endpoint`。
- **TCP+TLS（PC 桌面端可选）**：传入 `--transport=tcp`（可选 `--tcp=tls://127.0.0.1:8445` 覆盖），使用 Godot 4 原生 `StreamPeerTCP` + `StreamPeerTLS`（关闭 Nagle）并按 4 字节大端长度前缀 + Protobuf 与 Gate 通信，上层 RPC、心跳、AOI 与推送逻辑完全一致。
- 移动端原生客户端可请求 `transport: "kcp"` 获取 KCP/UDP 端点并采用相同 4 字节大端长度帧 + `kcp-go` 极速参数对接。

![两个远端玩家和一个 NPC 的真实联机截图](images/frontier.png)

## 启动

使用 Windows Godot 4.8 stable 和 WSL Ubuntu 验证。服务端需要 Go 1.27、curl、127.0.0.1:2379 上的 etcd，以及按 [README](../README.md) 配好的 MongoDB 和 Redis。先停止同 app 下已有的 Game、World 和旧版 Home，避免混用大小地图。

在 WSL 仓库根目录执行以下命令。

```bash
bash tools/small-world.sh
```

脚本构建 bin/game、bin/world 和 bin/gate，启动西区 World、东区 World 、一个 Game 和一个 Gate。默认由东区进程发起一个 NPC 巡逻。仅 Game 加载私有配置。脚本读取 base.toml、dev.toml 和存在时的 secret.toml，环境变量优先。日志写在 bin 下。它不会安装或启动数据库。等到 Ready 提示后，另开终端启动客户端。Ctrl+C 停止这一组服务。若 8080 已占用，启动脚本前设置 GRAIN_GATE_PORT 并给客户端传入相同端口。不要给四个进程使用同一个 GRAIN_METRICS_ADDR。

从 WSL 调用已安装的 Windows 编辑器，按 F5 运行。也可以在 Godot 项目管理器导入 client/project.godot。

```bash
/mnt/d/apps/Godot/godot.exe --editor --path "$(wslpath -w "$PWD/client")"
```

直接启动游戏窗口可去掉 --editor。正式多协议集群（`bash tools/formal-world.sh`）下，现在在 Windows PowerShell 中直接启动即可默认以 `https://127.0.0.1:8443` + `TCP+TLS` 进入登录界面（无需手动拼参数；日志排查可换用 `godot_console.exe`，WSL 发行版名称按实际替换）：

```powershell
& 'D:\apps\Godot\godot.exe' --path '\\wsl.localhost\Ubuntu\home\shifang\wpace\gopoj\grain_game\client'
```

如需通过命令行覆盖登录服或强制严格 TLS 校验，仍可附加 `-- --auth=https://your-auth-host:8443 --transport=tcp --strict-tls`。VS Code 用户也可直接运行 [tasks.json](../.vscode/tasks.json) 中的 `Godot 4.8 Client (PC TCP+TLS)` 任务。若使用小世界游客模式，仍可传入 `--url=`：

```powershell
& 'D:\apps\Godot\godot.exe' --path '\\wsl.localhost\Ubuntu\home\shifang\wpace\gopoj\grain_game\client' -- --url=ws://127.0.0.1:8080/ws
```

## 操作与验收

| 操作 | 预期 |
|---|---|
| 创角阵营选择 | 角色创建栏可选择 **守望联盟 Dawn（蓝）** 或 **灰烬部落 Ember（红）**，入服后披风、脚下光圈与头顶名牌按阵营染色；安全区广场（`TOWN`，`±32m`）全面禁止 PvP 与 PvE 进攻技能，怪物均出生并游荡于安全区外，离开广场进入野外（`FIELD`）可打怪或对敌对阵营玩家施放攻击 |
| WASD | 沿相机水平方向在 3D 起伏地形上移动（骑乘或穿戴游侠战靴同步提升真实步幅速度） |
| 按住右键拖动、滚轮 | 环绕相机、缩放 |
| 左键点击 / Tab | 选中 3D 视野内的巡逻 NPC 或远端玩家（`Tab` 优先按距离循环切换敌对目标），目标脚下出现金色旋转锁定光圈，屏幕顶部正中弹出目标阵营/距离/血条框 |
| 1 / 2 / 3 / 4 / R（或点击底部技能栏） | 非建造模式下：`1`/空格施放 **斩击**（扇形剑气 3D 特效 + 目标飘红字伤害 + `HitstopMs` 命中顿帧 + 敌对 NPC 反击橙字；目标破防失衡时高亮提示可处决；**骑乘状态下禁止攻击**并提示下马）、`2` 施放 **战吼**（金色扩散光环 + 底部状态条显示 `[BUFF] 战吼 ATK+40` 倒计时）、`3` 施放 **自愈**（绿色光环 + 回血绿字）、`4` 施放 **火球术（Pyroblast）**（屏幕下方弹出 400ms **GAS 吟唱进度条**，吟唱期间移动触发「移动打断施法!」，读条期间按键进入 **200ms 客户端预输入缓冲** 自动衔接）、`R` 阵亡后**传送回安全区满血复活**；技能栏上方常驻 **精力 / 定力条**、**目标定力条** 与 **GAS Buff / 原子状态标签条**（实时响应服务端 `CombatEventPush`，受控时自动置灰禁按技能） |
| E / Shift / C / V（动作打铁与博弈） | 通过高频 `ROUTE_AVATAR` 直连 `CombatAction`（`10708`）执行：`E` 触发 **卸势弹反**（开启精准弹反窗并高亮按钮，弹反命中叮声特效）、`Shift` 触发 **闪避无敌帧**（客户端主动冲锋/闪避位移预测 + 服务端权威校正，定身受控时置灰禁按）、`C` 触发 **仁王残心回精与净化常世阵**、`V` 触发 **倒地受身**；被击飞/击落/击退时由 `CombatEventPush.motion` 驱动 3D 抛物线快进插值；百人同屏下自动启用 **三级 `GameplayCue` 渲染预算**（主角/目标优先，人群每帧上限 12 路、总活跃上限 48） |
| X（或点击技能栏 `[X] 易武`） | 通过高频 `ROUTE_AVATAR` 直连 `SectService.SwitchWeapon`（`11708`）在战中实时切换主/副武器心法（支持同武器不同门派心法如《无名剑法》⇄《九剑心经》），服务端原子热换奇穴效果、触发新心法易武连招技，并同步切换主角与周围玩家 3D 武器外观 |
| K | 开关 **门派、双武器心法与剑三式奇穴面板**（带 `X` 关闭按钮）：查看主门派归属/声望/当前主副心法、一键拜师习得他派心法、装备双武器心法组合、脱战切换互斥奇穴（战斗中锁定）、查看门派日常进度并一键领取金币与声望奖励 |
| P | 开关 **5/10/20 人 × 普通/英雄 去奶妈机制团本面板**（调用 `RaidService` `11800..11807`，带 `X` 关闭按钮）：按规模/难度浏览与创建/加入/离开隔离团本、查看 Boss 当前阶段/横幅/护盾/定力/狂暴倒计时、一键交互显式场景机关（`灵泉晶柱` 有限回血 / `破盾符柱` 破盾削韧）以及领取周常首通金币与材料奖励 |
| N | 开关 **装备锻造、强化精炼与词条洗练面板**（调用 `ForgeService` `11900..11903`，带 `X` 关闭按钮）：查看 4 类打造配方并一键锻造带随机词条装备、强化已穿戴或背包装备（失败不碎装/不掉级，累计祝福值满 100 保底必成）、洗练 `eff_affix_*` 词条并实时改写技能 |
| U | 开关 **帮会战 / 阵营据点攻防战面板**（调用 `BattlefieldService` `12000..12004`，带 `X` 关闭按钮）：加入 50v50 帮会战或阵营攻防战、实时查看西关/中路/东营三据点占领进度与城门堵门人数，一键推进至中路 2.8m 城门卡位或激活潜行穿步（`DefenseNoUnitCollision`）穿敌方防线绕后偷点 |
| I | 开关居中无遮挡的背包与角色装备格面板（带 `X` 关闭按钮），展示 **武器槽 / 护甲槽 / 战靴槽**（点击槽位直接卸下）与按分类标签（`[装备]/[消耗]/[材料]/[任务]` + `[锁]/[绑]`）展示的背包物品（**双击直接触发 `UseItem` 使用消耗品或穿戴装备**，并提供「使用/穿戴」「整理背包」「锁/解锁」「全部卸下」按钮）；穿戴 **铁剑** / **边境大剑** 时主角与远端玩家 3D 模型实时手持银剑或发光金大剑 |
| G（或点击技能栏坐骑） | 上下 **边境战马（Frontier Steed）**，主角与远端玩家实时呈现 3D 战马模型并提升移速 |
| Q / 右侧任务追踪栏 | 小地图下方常驻任务追踪面板，点击按钮或按 `Q` 接取 **Clear Frontier Patrol**，击杀 2 名巡逻 NPC 后自动更新计数并掉落狼皮，点击一键领奖获得 500 金币与 **边境大剑** |
| M | 开关正式版邮箱面板（带右上角 `X` 关闭按钮，支持未读/附件红点、读取详情、单封领取、一键全领、安全删除、清理已读及**写信/寄金币表单**） |
| T | 开关 **多主城自由传送 & 溢出卫星城镇面板**（调用 `CityService` `ListCities`/`TeleportCity`：查看守望王都 / 灰烬要塞 / 自由商港实时人数与负载灯、推荐空闲主城、卫星城镇临时集市状态，勾选“爆满自动导流”后可一键传送或自动重定向至开放中的卫星城镇）；进服同时自动拉取并响应通用红点 `RedDotPush` |
| Enter | 聚焦左下角实时聊天框发送世界聊天（`/w <角色ID> <消息>` 支持私聊，实时接收玩家与系统广播推送） |
| B | 开关建造预览并认领默认地块（建造模式下 `1`/`2`/`3` 放置、撤销、保存蓝图） |
| F / F3 | `F` 开关 10 米 AOI 圈；`F3` 开关调试层（地块、东/西区、节点、容量、限入原因、**AOI 编码模式 `BitPack v1` / `Protobuf`、最近包体字节、帧统计、Tier2Lite 远景实体数**与最近 6 条迁移） |
| ESC | 分层关闭：先取消输入框焦点 → 关闭已打开的邮箱/背包/主城传送/门派奇穴/团本大厅/装备锻造/帮会战场/F3 调试/建造模式 → 无打开面板时弹出系统菜单（继续游戏 / 返回选角） |
| 从出生点朝西移动 | 跨金色东/西区道路边界，Region X 变成 -1，Node 切换，Epoch 增长 |
| 走到地图外沿 | 橙色边界外的移动被拒绝，HUD 显示 BLOCKED |

右上角地图北朝上，中心方框标记默认非战斗区（`±32m`）。客户端通过 `SurfaceTool` 按服务端同款 `TerrainHeightCm` 公式实时生成 3D 起伏地形网格（中央 12 米石板广场 + 金色东西分界路 + 丘陵山坡 + 4 座与 `DefaultStaticMap()` 对齐的牌坊 + 广场灯笼 + 贴地松树），并在 `±32m` 安全区边界架设**半透明呼吸光幕与四角符文柱**，进出光幕时屏幕弹出渐隐提示横幅。HUD 显示服务器位置、阵营、区域、节点、迁移版本、附近实体数、推送序号、接收包数、血量/生死状态、心跳 RTT 和 FPS。

## 实现与协议

- [main.gd](../client/main.gd) 作为顶层场景协调器驱动移动预测、远端插值与战斗动作输入；国风武侠 3D 资产注册表（Plan B：VRoid/VRM + Mixamo 动捕 + 东方武器/坐骑自动发现）位于 [asset_catalog.gd](../client/asset_catalog.gd)，单实体骨骼模型 / `AnimationTree` 状态机 / `BoneAttachment3D` 武器挂点 / Hitstop 骨骼定格 / `Tier2Lite` 远景降频与程序化分型兜底位于 [entity_rig.gd](../client/entity_rig.gd)，3D 战斗特效、卸势火花、震屏与百人同屏三级 `GameplayCue` 预算位于 [vfx_manager.gd](../client/vfx_manager.gd)，3D 地形/安全区光幕/程序化几何构造位于 [world_view.gd](../client/world_view.gd)；美术资产导入与 Mixamo 重定向教程见 [国风武侠美术与动作接入指南](client-wuxia-assets.md)。各大 UI 面板模块化拆分至 [ui/auth_panel.gd](../client/ui/auth_panel.gd)、[ui/combat_hud.gd](../client/ui/combat_hud.gd)（目标框/精力定力条/Buff 条/吟唱条/10 槽动态技能栏/复活浮层）、[ui/bag_panel.gd](../client/ui/bag_panel.gd)（含装备 `+Lv` 与词条数量展示）、[ui/mail_panel.gd](../client/ui/mail_panel.gd)、[ui/city_panel.gd](../client/ui/city_panel.gd)、[ui/sect_panel.gd](../client/ui/sect_panel.gd)（含心法→技能栏 1..4 动态元数据映射，易武切武后技能栏实时变招）、[ui/raid_panel.gd](../client/ui/raid_panel.gd)（5/10/20 人团本大厅、Boss 阶段 HUD、显式场景机关与周常奖励）、[ui/forge_panel.gd](../client/ui/forge_panel.gd)（打造/强化保底/词条洗练）、[ui/battlefield_panel.gd](../client/ui/battlefield_panel.gd)（50v50 帮会战与阵营据点攻防战）与 [ui/overlay_panels.gd](../client/ui/overlay_panels.gd)；[map.gd](../client/map.gd) 绘制小地图。服务端 (X,Y) 厘米映射为 Godot (X,0,Z) 米。角色位置以应答为准，不做本地碰撞裁决。
- [network.gd](../client/network.gd) 在帧循环调用 WebSocketPeer.poll。每次启动随机生成 32 字节游客密钥，断线后间隔 2 秒复用密钥重连，重启应用会更换身份。首次零位移加入后订阅 AOI。移动间隔至少 50 ms，每次最多一个在途，轴向单步 29 cm。每 3 秒心跳，静止 10 秒刷新一次角色。高 RTT 会降低移动速度。连续性依赖服务端实体尚未过期。
- [rpc_ids.gen.gd](../client/rpc_ids.gen.gd) 由 `make proto`（[tools/rpcgen](../tools/rpcgen/main.go)）直接从服务端外网 `.proto` 的 `option (ret.rpc)` 自动生成 `RpcIDs` 常量类，[network.gd](../client/network.gd) 全面引用 `RpcIDs.*` 避免手写数字 ID 漂移。
- [wire.gd](../client/wire.gd) 是手写 Protobuf 子集与 **E03 量化位压缩（BitPack v1）原生 GDScript 解包器**：支持 63 位整数 varint、64 位 ZigZag、IEEE 754 `float32`、未知 wire type 跳过，完整编解码 `CombatAction`（`10708`）、扩展 `CastSkill`（瞄准/朝向/顿帧/定力精力/原子掩码）、`CombatEventPush`（`10709` 含裁剪 Buff 与强制运动）、`SectService`（`11700..11708` 门派/双武器心法/奇穴/易武切武）、`RaidService`（`11800..11807` 5/10/20 人团本/场景机关/周常进度）、`ForgeService`（`11900..11903` 打造/强化保底/词条洗练及 `BagItemView` 强化词条字段）、`BattlefieldService`（`12000..12004` 帮会战与阵营据点攻防战）及 `Move.Nearby` 状态掩码，以及 `WatchArea(accept_packed=true, accept_zstd=false)` 协商后的 `AreaDelta.packed_snapshot` 解包。[wire_test.gd](../client/wire_test.gd) 包含完整 BitPack、S04 战斗协议、M01 门派/易武协议、M02 团本协议、M03 锻造协议与 M04 战场协议共 11 组往返断言。
- 连接超过 5 秒未就绪、请求超过 12 秒、非零业务错误或推送序号断档时重新连接并重建视野。不会重放未确认的位移。客户端只使用心跳、移动和 AOI 协议，不请求签到或排行榜。

## 自动验证

在干净的小世界运行，保留一个巡逻 NPC，确保从出生点向西可通行。成功时输出 SMOKE OK。测试同时检查负坐标越界后切换执行节点、NPC 增量更新和服务端下发的地图范围。

```bash
/mnt/d/apps/Godot/godot_console.exe --headless --path "$(wslpath -w "$PWD/client")" -- --smoke
```

使用 --peers 同时启动两个无窗口实例可检查双向可见，成功输出 PEER OK。--preview 用图形窗口保存 client/preview.png 后退出。测试之间建议重启服务或等待上批角色过期。若持续 Offline，先从 Windows 确认 http://127.0.0.1:8080/readyz 返回 204，再核对 WSL 本地端口转发。不要将游客密钥写入日志。
