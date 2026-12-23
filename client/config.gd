extends RefCounted
# 客户端默认连接配置：修改下方常量即可调整默认登录服地址、预设列表与默认传输协议。

const DEFAULT_AUTH_URL := "https://127.0.0.1:8443"
const DEFAULT_TRANSPORT := "tcp" # "tcp" (PC TCP+TLS) | "ws" (WebSocket WSS)
const DEFAULT_INSECURE_TLS := true

# 登录界面下拉框展示的预设登录服务器列表，可按需直接增删或修改。
const AUTH_SERVERS := [
	{"label": "本地默认 (127.0.0.1:8443)", "url": "https://127.0.0.1:8443"},
	{"label": "本地主机 (localhost:8443)", "url": "https://localhost:8443"},
]
