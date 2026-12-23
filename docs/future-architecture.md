# 无缝大世界前沿架构演进规划

本文记录面向万级至十万级同时在线（CCU）的行业前沿无缝大世界 MMO 演进设计，作为 `grain_game` 现有架构（Gate 多协议统一接入 + Grain Actor + 东西区空间模拟 + 租约跨界 + Game/World/Housing/Social/Match/Trade 拆分）的后续演进蓝图（对应 [实施清单](roadmap.md#p4-前沿无缝大世界演进规划) 中的 **E01–E06**）。

---

## E01 幽灵镜像（Ghost Entity）与滞回带无锁跨界

- **现状与瓶颈**：当前 [region.go](../apps/world/internal/scene/region.go) 采用固定边界，跨界时由 Avatar 发起多区 `LOCK → SOLVE → SYNC → APPLY → RELEASE` 租约协作，高并发边界聚集时易产生租约排队。
- **目标架构**（借鉴 BigWorld / Star Citizen）：
  - 在相邻 Region 之间设立 **10–20m 重叠区（Overlap / Ghost Zone）**。
  - 实体进入重叠区时，源 Region 异步向邻区同步只读 **Ghost 副本**，邻区玩家可无缝看见、锁定与预测碰撞。
  - 引入 **滞回阈值（Hysteresis，如越界 +300cm 才切权）**，防止玩家在 `X=0` 边界反复横跳引发迁移抖动。
  - 切权改为单向 `HandoverToken + Epoch` 所有权移交，原区即时降级为 Ghost，从高频移动热路径彻底移除多区分布式锁。

## E02 动态网格切分（Dynamic Server Meshing）与主城位面（Layering）

- **现状与瓶颈**：当前热点保护依靠 [hot.go](../apps/world/internal/scene/hot.go) 的动态限入（`EntryDenied`），在单点聚集数百人时会拒绝后续玩家进入。
- **目标架构**：
  - **非战斗主城/安全区（高密度社交）**：引入 **动态位面（Layering / Phasing）**，单区超过阈值自动分裂平行位面；同队/同公会优先分配至同位面，支持一键切线。
  - **野外大团战（真同屏 GVG/GVE）**：采用 **动态 BSP / 四叉树空间切分**，按实时实体密度移动分割线，将单一热点区域分裂到多核/多机协同计算，热度回落后自动合并。

## E03 Gate 按区订阅裁剪、分级 LOD AOI 与位压缩

- **现状与瓶颈**：当前 World 通过 `PublishGlobal` 向全部 Gate 广播所有 `RegionBatch`，Gate 对所有附近实体以固定 230ms 推送原样 Protobuf。
- **目标架构**（借鉴 UE5 Iris / Replication Graph / 千人同屏）：
  1. **按需订阅（Region Interest PubSub）**：Gate 仅聚合本机在线玩家所在的 `RegionSet + 邻接九宫格` 订阅频道，无玩家区域 0 推送。
  2. **三级 LOD 频率 + 优先级调度**：
     - Tier 0（0–15m / 队友 / 战斗目标 / Boss）：`20Hz` 高精度同步；
     - Tier 1（15–40m）：`5Hz` 常规同步；
     - Tier 2（40–80m 远景人群）：`1–2Hz` 仅同步位置与朝向。
  3. **单连接带宽预算（Per-Client Budget）**：每连接设下行上限（如 `16–32 KB/s`），通过优先级累加器调度，千人同屏不撑爆弱网缓冲区。
  4. **坐标量化与位打包**：相对区原点采用 `int16` 厘米定点数 + `uint8` 朝向 + 状态位掩码 + 批 `zstd` 压缩，进一步降低 60%–75% AOI 带宽。

## E04 固定 Tick 延迟补偿、GAS 技能引擎与 3D NavMesh

- **服务端延迟补偿（Server Rewind）**：Region 以固定 20Hz 维护最近 500ms 的实体坐标环形历史表；弹道/指向性技能按连接平滑 RTT（设防作弊上限 250ms）回溯命中判定，解决高延迟下“屏幕上打中却空大”的问题。
- **数据驱动技能与状态机（GAS 模式）**：统一拆分 `前摇 → 判定帧 → 后摇`，支持受控/移动打断；Buff 叠层、互斥、免疫与驱散全部由 Tag 矩阵与配表驱动。
- **3D 服务端导航与视线（Recast/Detour NavMesh）**：替代当前 2D 高度函数 + 简易几何碰撞，支撑多层建筑、桥梁、悬崖寻路、LOS 视线遮挡防隔墙施法与 3D 反作弊校验。

## E05 Region SoA/ECS 内存布局、Outbox 资产账本与热更

- **SoA（Structure of Arrays）热点引擎**：将 Region 内高频空间索引、移动与战斗数据从分散堆指针 `map[ID]*Entity` 迁移至连续紧凑数组（`Positions[]`、`Vels[]`、`HPs[]`、`Flags[]` + Flat Spatial Hash），显著降低 CPU Cache Miss 与 Go GC 扫描开销。
- **跨服资产严格一致（Outbox + Ledger）**：邮件寄金、拍卖行、跨服交易引入数据库事务写 `AssetLedger` + `Outbox` 异步可靠投递与全局每日总量对账审计，消灭跨进程宕机悬挂窗口。
- **不停服配表与脚本热更**：策划配表版本经 etcd/对象存储广播，服务通过 `atomic.Pointer` 无锁热切换；活动/任务逻辑支持 Lua/WASM 沙箱热重载。

## E06 KCP 无感连接迁移、全链路追踪与反作弊风控

- **Wi-Fi / 5G 无感连接迁移（Connection Migration）**：仿 QUIC Connection ID，在 KCP/UDP 报文外层携带 `SessionID + HMAC`，客户端网络切换导致源 IP/端口变更时，Gate 直接无感切换对端 UDP 地址，免断线重连。
- **边缘加速（Edge PoP）**：客户端就近接入低延迟边缘节点，边缘到核心机房走内网专线。
- **可观测性与风控**：全链路注入 OpenTelemetry `TraceID` 贯通 `Gate → Game → World → DB`；记录关键移动与经济事件流用于异常移动/刷金风控打分与确定性回放审计。
