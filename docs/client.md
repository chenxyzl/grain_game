# Godot 4 + GDScript 客户端

客户端现支持正式账号流程与开发游客模式。正式模式下先通过 HTTPS 登录 Auth、拉取服务器列表并申请一次性入服票据，再通过 WSS 首帧提交 `AuthHandshake (10009)`，随后列出/创建/选择角色并进入世界；开发模式不传 `--auth=` 时沿用原游客快速联调路径。详见[登录与授权流程](server-design.md#登录与授权流程)。

### 正式登录参数与界面

启动时传入 `--formal` 或 `--auth=https://127.0.0.1:8443` 会显示登录/选服/选角覆盖层，所有 HTTP 与协议错误（如凭据错误、限流、封禁、创角冲突或服务不可用）均在红色提示栏展示，密码框开启 `secret = true` 且不会写入 URL。按 `ESC` 可发送 `LeaveWorld (10013)` 返回选角界面。自动联调可附加 `--user=... --pass=... --server=... --char=... --insecure-tls`（仅限本地自签证书）。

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

直接启动游戏窗口可去掉 --editor。正式多协议集群（`bash tools/formal-world.sh`）下，可在 Windows PowerShell 以 PC 端 TCP+TLS 登录（日志排查可换用 `godot_console.exe`，WSL 发行版名称按实际替换）：

```powershell
& 'D:\apps\Godot\godot.exe' --path '\\wsl.localhost\Ubuntu\home\shifang\wpace\gopoj\grain_game\client' -- --auth=https://127.0.0.1:8443 --transport=tcp --insecure-tls
```

VS Code 用户也可直接运行 [tasks.json](../.vscode/tasks.json) 中的 `Godot 4.8 Client (PC TCP+TLS)` 任务。在 Windows PowerShell 中也可直接运行下面的命令，路径按实际仓库位置修改。

```powershell
& 'D:\apps\Godot\godot.exe' --path '\\wsl.localhost\Ubuntu\home\shifang\wpace\gopoj\grain_game\client' -- --url=ws://127.0.0.1:8080/ws
```

## 操作与验收

| 操作 | 预期 |
|---|---|
| WASD | 沿相机水平方向移动，蓝色人物为自己 |
| 按住右键拖动、滚轮 | 环绕相机、缩放 |
| F | 开关 10 米 AOI 圈，脚下小圈为 40 cm 半径 |
| F3 | 开关调试层，显示地块归属、东/西区、节点、实体构成、非战斗/战斗区容量与 80% 恢复阈值、热点/限入原因和最近 6 条迁移事件 |
| M | 开关正式版邮箱面板（带右上角 `X` 关闭按钮，支持未读/附件红点、读取详情、单封领取、一键全领、安全删除、清理已读及**写信/寄金币表单**） |
| I | 开关背包与装备面板（带右上角 `X` 关闭按钮，显示属性、已装备槽位与背包物品，支持点击穿戴/卸下） |
| Enter | 聚焦左下角实时聊天框发送世界聊天（`/w <角色ID> <消息>` 支持私聊，实时接收玩家与系统广播推送） |
| ESC | 分层关闭：先取消输入框焦点 → 关闭已打开的邮箱/背包/F3 调试/建造模式 → 无打开面板时弹出系统菜单（继续游戏 / 返回选角） |
| Space / Q / G / B | 攻击目标 NPC（Slash）、接取任务、上下坐骑、开关建造预览并认领默认地块（底部常驻快捷键提示条） |
| 从出生点朝西移动 | 跨金色边界，Region X 变成 -1，Node 切换，Epoch 增长 |
| 跨南北边界 | Region Y 变化，同一侧可继续由相同节点执行 |
| 再开一个窗口 | 附近出现紫色角色，头顶仅显示 ID 末三位，橙色为 NPC |
| 走到地图外沿 | 橙色边界外的移动被拒绝，HUD 显示 BLOCKED |

右上角地图北朝上，中心方框标记默认非战斗区。当前场景的地面、树木和牌坊是客户端程序化装饰，没有服务端静态碰撞。地图和网格以默认小世界为设计基准，自定义安全区以服务端 TOWN 标志为准。HUD 显示服务器位置、区域、节点、迁移版本、附近实体数、推送序号、接收包数、心跳 RTT 和 FPS。

## 实现与协议

- [main.gd](../client/main.gd) 构建 3D 场景、角色与 HUD，处理输入、远端增删和插值。[map.gd](../client/map.gd) 绘制小地图。服务端 (X,Y) 厘米映射为 Godot (X,0,Z) 米。角色位置以应答为准，不做本地碰撞裁决。
- [network.gd](../client/network.gd) 在帧循环调用 WebSocketPeer.poll。每次启动随机生成 32 字节游客密钥，断线后间隔 2 秒复用密钥重连，重启应用会更换身份。首次零位移加入后订阅 AOI。移动间隔至少 50 ms，每次最多一个在途，轴向单步 29 cm。每 3 秒心跳，静止 10 秒刷新一次角色。高 RTT 会降低移动速度。连续性依赖服务端实体尚未过期。
- [wire.gd](../client/wire.gd) 是手写 Protobuf 子集，支持此演示所用的非负 varint、ZigZag sint32 和长度分隔字段。游客 ID 保持 63 位整数，视野以类型加完整 ID 为键。尚未接入通用协议生成器或正式账号系统。新增字段若使用其他 wire type 需先扩展解析器。
- 连接超过 5 秒未就绪、请求超过 12 秒、非零业务错误或推送序号断档时重新连接并重建视野。不会重放未确认的位移。客户端只使用心跳、移动和 AOI 协议，不请求签到或排行榜。

## 自动验证

在干净的小世界运行，保留一个巡逻 NPC，确保从出生点向西可通行。成功时输出 SMOKE OK。测试同时检查负坐标越界后切换执行节点、NPC 增量更新和服务端下发的地图范围。

```bash
/mnt/d/apps/Godot/godot_console.exe --headless --path "$(wslpath -w "$PWD/client")" -- --smoke
```

使用 --peers 同时启动两个无窗口实例可检查双向可见，成功输出 PEER OK。--preview 用图形窗口保存 client/preview.png 后退出。测试之间建议重启服务或等待上批角色过期。若持续 Offline，先从 Windows 确认 http://127.0.0.1:8080/readyz 返回 204，再核对 WSL 本地端口转发。不要将游客密钥写入日志。
