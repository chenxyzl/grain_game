# 无缝大世界前沿架构演进规划

本文记录面向万级至十万级同时在线（CCU）及 **World 节点零停服滚动热升级** 的行业前沿无缝大世界 MMO 演进设计，作为 `grain_game` 现有架构（Gate 多协议统一接入 + Grain Actor + 多 World 东西区空间模拟 + 租约跨界 + Game/World/Housing/Social/Match/Trade 拆分）的后续演进蓝图（对应 [实施清单](roadmap.md#p4-前沿无缝大世界演进规划) 中的 **E01–E06**）。

> **实施进展（2026-12-26）**：**P4 前沿无缝大世界演进规划（`E01`–`E06`）已 100% 完成代码落地与 `-race` 验证**（详见 [architecture.md](architecture.md#e02-动态网格切分dynamic-server-meshingworld-零停服状态热移交与无位面主城疏导) 至 [E06](architecture.md#e06-kcp-无感连接迁移opentelemetry-otlp-追踪与反作弊行为风控)）。当前全仓研发规划已全部收口，剩余项仅为需多物理机/真实云环境现场验收的 **C04–C07、D06**。

---

## E02 动态网格切分（Dynamic Server Meshing）、World 无感热移交与无位面主城疏导（已落地）

- **现状与瓶颈**：
  1. **无法零停服热替换 `World` 节点**：当前 `World` 的 `Region`、`Avatar`、`CombatActor` 为纯内存瞬态态；若对同一分片直接“启新停老”，Rendezvous 哈希重分布会令老节点直接丢弃内存并在新节点空表重建，导致玩家闪断、战斗/NPC 复位（详见 [不停服修复边界](operations.md#3-基于-grain-的启新停老滚动替换机制与现状边界)）。
  2. **热点保护偏刚性**：当前热点保护依靠 [hot.go](../apps/world/internal/scene/hot.go) 的动态限入（`EntryDenied`），在单点聚集数百人时会拒绝后续玩家进入，且静态东西区切分无法随负载自动扩缩容。
  3. **坚持“唯一真实大世界”体验原则（不采用主城位面 Layering / Phasing）**：位面分层会割裂玩家社交（同坐标互不可见、切线读条），违背无缝大世界定位；主城聚集通过“无战斗高容 + 多主城自由传送 + 周边卫星城镇溢出动态开放业务”三层疏导体系解决。
- **目标架构**（分阶段先解“无感热移交”，再扩“动态网格分裂/合并与无位面主城疏导”）：
  1. **动态网格控制面（Mesh Topology / Authority Table）**：由单一权威协调器（或 etcd 版本化拓扑表）维护 `Region / 动态网格块 -> 目标 World Node` 的显式归属与单调 `meshEpoch`，替代隐式哈希漂移，确保新老 `World` 节点接入与排空完全可控、单写者严格受 `meshEpoch` 栅栏保护。
  2. **World 无感状态热移交（Live Region Handover，解锁 World 不停服热升级）**：
     - 升级或缩容老 `World` 节点时，控制面将目标网格标记为 `Draining -> HandingOver`；
     - 老节点在帧边界暂停写入 → 导出 `Region` 权威快照（实体位置/速度/Epoch/限入区、关联 `Avatar` 属性与 `connGen`、活跃 `Combat` 单位/血量/冷却/NPC AI 状态与复活计时）→ 传输至新版 `World` 节点完成预热恢复 → 控制面原子推进 `meshEpoch` 切流 → 老节点释放内存与租约；
     - 移交任一步失败可原位回滚恢复老节点服务，做到**新版 `World` 启新停老期间玩家不断线、不瞬移、战斗不重置**。
  3. **动态网格切分（野外大团战真同屏与大主城跨节点摊薄）**：采用 **动态 BSP / 四叉树空间切分**，按实时实体密度移动分割线，通过上述同一套热移交协议将单一热点区域（含大主城核心广场与野外团战区）分裂到多核/多机协同计算，热度回落后自动合并；野外极端超载仍保留热点限入保护帧率。
  4. **无位面主城三层疏导体系（替代传统位面分层）**：
     - **主城无战斗高容量模式**：在现有安全区 `2x` 容量（[hot.go](../apps/world/internal/scene/hot.go)）基础上，主城关闭玩家间物理碰撞（仅保留静态建筑碰撞，既降求解耗时又防堵门）、AOI 同步降频（如 `10Hz -> 5Hz`）并配合 `Nearest` 可见人数上限与社交关系优先（优先队友/公会/好友），显著拉高单主城承载上限；
     - **多主城物理分流与自由传送**：规划多座分散于不同 `Region`/`World` 节点的主城地图，依托 `I08` 全大区共享的 `Game`/`Trade`/`Social`/`Mail` 实现零割裂互通经济与社交；传送界面展示各主城实时负载灯并支持自由传送与空闲主城一键推荐；
     - **主城满载溢出 → 周边卫星城镇动态开放主城业务**：主城负载达高水位（如 `>= 85%`）时，由控制面广播触发周边卫星城镇临时激活主城核心业务（临时拍卖师/邮差/军需官/传送官）并在服务端区域校验白名单动态放行，对试图进入爆满主城的玩家弹出世界观提示并一键导流；待主城负载回落至低水位（如 `<= 70%`）并持续稳定（如 5 分钟）后，发收摊倒计时优雅回收，避免边界抖动与交易中途 NPC 消失。

## E01 幽灵镜像（Ghost Entity）与滞回带无锁跨界（已落地）

- **现状与瓶颈**：当前 [region.go](../apps/world/internal/scene/region.go) 采用固定边界，跨界时由 Avatar 发起多区 `LOCK → SOLVE → SYNC → APPLY → RELEASE` 租约协作，高并发边界聚集时易产生租约排队。
- **目标架构**（借鉴 BigWorld / Star Citizen，可与 E02 动态网格无缝协同）：
  - 在相邻 Region 之间设立 **10–20m 重叠区（Overlap / Ghost Zone）**。
  - 实体进入重叠区时，源 Region 异步向邻区同步只读 **Ghost 副本**，邻区玩家可无缝看见、锁定与预测碰撞。
  - 引入 **滞回阈值（Hysteresis，如越界 +300cm 才切权）**，防止玩家在 `X=0` 边界反复横跳引发迁移抖动。
  - 切权改为单向 `HandoverToken + Epoch` 所有权移交，原区即时降级为 Ghost，从高频移动热路径彻底移除多区分布式锁。

## E03 Gate 按区订阅裁剪、分级 LOD AOI 与位压缩（已落地）

- **现状与瓶颈**：当前 World 通过 `PublishGlobal` 向全部 Gate 广播所有 `RegionBatch`，Gate 对所有附近实体以固定 230ms 推送原样 Protobuf。
- **目标架构**（借鉴 UE5 Iris / Replication Graph / 千人同屏）：
  1. **按需订阅（Region Interest PubSub）**：Gate 仅聚合本机在线玩家所在的 `RegionSet + 邻接九宫格` 订阅频道，无玩家区域 0 推送。
  2. **三级 LOD 频率 + 优先级调度**：
     - Tier 0（0–15m / 队友 / 战斗目标 / Boss）：`20Hz` 高精度同步；
     - Tier 1（15–40m）：`5Hz` 常规同步；
     - Tier 2（40–80m 远景人群）：`1–2Hz` 仅同步位置与朝向。
  3. **单连接带宽预算（Per-Client Budget）**：每连接设下行上限（如 `16–32 KB/s`），通过优先级累加器调度，千人同屏不撑爆弱网缓冲区。
  4. **坐标量化与位打包**：相对区原点采用 `int16` 厘米定点数 + `uint8` 朝向 + 状态位掩码 + 批 `zstd` 压缩，进一步降低 60%–75% AOI 带宽。

## E04 固定 Tick 延迟补偿、GAS 技能引擎与 3D NavMesh（已落地）

- **服务端延迟补偿（Server Rewind）**：Region 以固定 20Hz 维护最近 500ms 的实体坐标环形历史表；弹道/指向性技能按连接平滑 RTT（设防作弊上限 250ms）回溯命中判定，解决高延迟下“屏幕上打中却空大”的问题。
- **数据驱动技能与状态机（GAS 模式）**：统一拆分 `前摇 → 判定帧 → 后摇`，支持受控/移动打断；Buff 叠层、互斥、免疫与驱散全部由 Tag 矩阵与配表驱动。
- **3D 服务端导航与视线（Recast/Detour NavMesh）**：替代当前 2D 高度函数 + 简易几何碰撞，支撑多层建筑、桥梁、悬崖寻路、LOS 视线遮挡防隔墙施法与 3D 反作弊校验。

## E05 Region SoA/ECS 内存布局、Outbox 资产账本与热更（已落地）

- **SoA（Structure of Arrays）热点引擎**：将 Region 内高频空间索引、移动与战斗数据从分散堆指针 `map[ID]*Entity` 迁移至连续紧凑数组（`Positions[]`、`Vels[]`、`HPs[]`、`Flags[]` + Flat Spatial Hash），显著降低 CPU Cache Miss 与 Go GC 扫描开销。
- **跨服资产严格一致（Outbox + Ledger）**：邮件寄金、拍卖行、跨服交易引入数据库事务写 `AssetLedger` + `Outbox` 异步可靠投递与全局每日总量对账审计，消灭跨进程宕机悬挂窗口。
- **不停服配表与脚本热更**：策划配表版本经 etcd/对象存储广播，服务通过 `atomic.Pointer` 无锁热切换；活动/任务逻辑支持 Lua/WASM 沙箱热重载。

## E06 KCP 无感连接迁移、全链路追踪与反作弊风控（已落地）

- **Wi-Fi / 5G 无感连接迁移（Connection Migration）**：仿 QUIC Connection ID，在 KCP/UDP 报文外层携带 `SessionID + HMAC`，客户端网络切换导致源 IP/端口变更时，Gate 直接无感切换对端 UDP 地址，免断线重连。
- **边缘加速（Edge PoP）**：客户端就近接入低延迟边缘节点，边缘到核心机房走内网专线。
- **可观测性与风控**：全链路注入 OpenTelemetry `TraceID` 贯通 `Gate → Game → World → DB`；记录关键移动与经济事件流用于异常移动/刷金风控打分与确定性回放审计。
