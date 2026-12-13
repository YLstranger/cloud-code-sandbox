# 架构与部署

```text
浏览器 React + Monaco ── 同源 HTTPS /api、SSE ──► Gin API ──► PostgreSQL
                                                    ▲
                专用 Linux Runner ── 内网 HTTPS /internal
                      │
                      └── Unix socket ──► Docker Engine ──► 每次一个 runsc 容器
            systemd 定时回收 ────────────────▲
```

API 和 Runner 从一个 Go module 分别构建两个二进制文件。Web 产物为静态文件。开发时使用 Vite 同源代理。生产网关对浏览器仅暴露 Web 与 /api，禁用 SSE 代理缓冲，内部路由和健康检查放在受控网络。API 与数据库位于控制面，专用执行节点仅能使用内部凭据与本机 Docker。开发 Compose 提供 PostgreSQL 和可选 API 服务，绝不挂载 Docker socket。

## 依赖与数据

|目录|职责与依赖|
|---|---|
|contracts、packages/api-client|OpenAPI 定义请求、结果及事件，生成 Go 数据类型与 openapi-fetch 类型。|
|apps/web|React Router 管路由，TanStack Query 管服务端缓存，Monaco 和 React 管当前草稿。刷新用工作区 ID 和运行 ID 恢复。|
|internal/model、catalog|共享协议、路径与大小校验、平台模板和受限配置。|
|internal/platform/httpapi、identity、workspace|Gin 路由适配，SCS 会话、bcrypt、登录限流和带所有权的工作区版本更新。|
|internal/execution|持有运行事务、快照、领取与清理凭据、配额、过期清扫及事件有序读写。|
|internal/runner|轮询、心跳、协调超时与取消、输出解码和批量上报。依赖 Control 与 SandboxProvider 接口。|
|internal/runtime|本地 Docker Engine API 实现、受信引导、容器配置及运行能力探针。|
|migrations、queries、internal/platform/db|goose 编号迁移与 sqlc 生成的身份查询。复杂队列与工作区事务直接使用 pgx。|

PostgreSQL 是唯一持久化事实来源。每个 Run 的创建、快照、排队事件同事务提交。任务行只会被首次执行领取一次。HTTP 领取响应丢失后由租约恢复，不重做请求对应的执行。输出每流按块缓存，最多约 60 毫秒或 32 KiB 触发批量提交，按持久化序号展示。同批两路输出只保证各流内部顺序。

SSE 每次从数据库读取至多 256 条已经提交的事件，同一查询获取最后序号与终态。空闲轮询间隔约 350 毫秒，连接最长 45 秒，重连重新认证。页面也从运行详情取状态。断线和浏览器关闭不影响任务。状态与清理的详细规则见 [领域文档](domain.md)。

## 运维

- API 通过 `GET /health/live` 表示进程存活，`GET /health/ready` 要求数据库可访问且运行表已迁移。正常返回 204，未就绪返回 503。两个检查均不能证明节点可运行程序。
- Runner 通过 `runner check` 执行双模板真实能力检查。正常模式在通过检查后才轮询领取。内网入口只有 `POST /internal/claim` 与 `POST /internal/report`。单个节点身份对应一个持久的 Docker 主机，凭据轮换需协调 API 与 Runner。
- API 清扫超期租约、到期快照与会话。Runner 独立定时器按平台归属和年龄清理残留。重启顺序、节点密钥配置、镜像准备和验收命令见 [Linux 部署](runtime.md)。
- 首版不依赖 Redis、Kafka 或 Kubernetes。当前单节点身份、短轮询和全局短事务串行领取适合小规模使用。关注持续积压、事件查询负载、实例清理失败、节点心跳和 lost 比例。
