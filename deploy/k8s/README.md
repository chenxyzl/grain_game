# Grain Game 生产容器与 Kubernetes 部署指南

## 1. 构建多阶段生产镜像

仓库根目录下使用单一参数化 [Dockerfile](../docker/Dockerfile) 为全部 9 类服务构建最小化非 root 镜像：

```bash
for svc in auth gate game world housing social match trade admin; do
  docker build -f deploy/docker/Dockerfile \
    --build-arg SERVICE="$svc" \
    --build-arg COMMIT_SHA="$(git rev-parse --short HEAD)" \
    --build-arg BUILD_TIME="$(date -u +%FT%TZ)" \
    -t "registry.example.com/grain-game/${svc}:latest" .
done
```

> 安全约束：`.dockerignore` 已显式排除 `config/secret*.toml` 与 `.env*`，严禁将任何凭据打入镜像。

## 2. 创建 Secrets 与部署

```bash
kubectl apply -f deploy/k8s/namespace-config.yaml

# 注入 TLS 证书（Auth / Gate / Admin 均通过 security.CertReloader 支持 K8s Secret 热更新，免重启 Pod）
kubectl -n grain-game create secret tls grain-auth-tls --cert=auth.crt --key=auth.key
kubectl -n grain-game create secret tls grain-gate-tls --cert=gate.crt --key=gate.key
kubectl -n grain-game create secret tls grain-admin-tls --cert=admin.crt --key=admin.key

# 通过 Vault / External Secrets 或命令行填充 grain-secrets 后部署全部 9 类服务
kubectl apply -f deploy/k8s/services.yaml
```

## 3. 扩容第二个 World（多服共享数据平面）

复制 `grain-world-s1-east` / `grain-world-s1-west` 与 `grain-gate-s1`，将 `GRAIN_WORLD_ID` 与 `GRAIN_GATE_SERVER_ID` 改为 `s2` 即可直接挂载至同一套共享 `Game` / `Auth` / `Housing` / `Social` / `Match` / `Trade` / `Admin` 集群。
