# MVP 实施计划

初检为空目录，已初始化 Git main。目标平台为 Linux 独立执行节点，Windows 负责前端、API 与数据层测试。每项只按实际验证结果更新。

|阶段|实现与退出条件|2026-12-13 验收进度|
|---|---|---|
|1 工程与身份|锁定依赖、契约生成、迁移、双账号登录和越权测试|本地通过，Compose 和远程 CI 未运行。|
|2 Python|保存、快照、领取、runsc 执行、日志、结果可重现|实现已接入。工作台、排队和协议通过，真实解释器闭环待验。|
|3 可靠性|取消、重连、配额、失联恢复、压力与隔离负测|数据库、协议、竞态和拒绝降级通过。真实停止、进程故障和隔离负测待验。|
|4 Node.js 与交互|两模板、历史重跑、构建、浏览器测试与部署说明|两模板浏览器流程、快照和构建通过。真实 Node.js 和节点部署待验。|

## 本机实测记录

空仓库初始化为 main。Windows 上使用 Go 1.27.2、Node.js 20.19.0、pnpm 10.30.3、PostgreSQL 16.15 和 Chrome。独立数据库只监听回环地址。没有在 API、Runner 宿主或浏览器执行提交的程序。

|检查|结果|
|---|---|
|task setup、fmt、generate、verify|通过。含 OpenAPI 双端类型、sqlc diff、Go 依赖检查、vet、ESLint、TypeScript、Prettier、常规 Go 测试与 14 项 Vitest。|
|api migrate、api init-users|两次编号迁移应用至版本 2，创建 alice、bob，凭据随机生成。|
|task integration|8 项真实 PostgreSQL 测试通过。覆盖双账号所有权、CSRF、登录限流、路径与冲突、幂等、旧快照、配额、并发领取、取消竞争、租约失效、清理确认与保留期。包括实际 HTTP 重新启动并复用数据库，保留会话，SSE 按 Last-Event-ID 恢复且不重复。内部输出和结果是协议测试数据。|
|go test -race -count=1 -timeout 120s ./...|连接独立 PostgreSQL 通过。Runner 编排用测试替身验证取消、超时、内存标记、双流限额、失联核对、清理失败与启动歧义。|
|task build|Windows API 和 Runner、Vite 产物通过。另完成 Linux amd64 两个二进制的交叉编译。Monaco 所在的工作台分包 gzip 约 789 KiB，Vite 有体积提示。|
|task e2e|7 项通过。2 项用真实 API、数据库和 Chrome 检查双模板多文件编辑、刷新、排队取消、终态事件、快照重跑、改名删除和退出。5 项模拟浏览器响应验证重连去重、文本注入保护、冲突、断线幂等、配额、非法路径、入口切换和窄屏。|
|故障与节点检查|未就绪数据库返回 503，存活检查仍为 204。Windows Runner 拒绝运行，WSL Ubuntu 的 Linux Runner 在 Docker socket 缺失时返回错误。验证了隔离开关缺失时 Task 拒绝启动专项测试。|

## 仍需受控执行节点

1. 本机 WSL 未安装 Docker/runsc，未发现已配置的专用节点。未拉取镜像、启动真实容器、运行 Compose、安装 systemd 服务或执行远程 CI。systemd 仅完成临时替换二进制路径后的静态校验。未公网部署。
2. 按 [节点手册](../runtime.md) 准备两个 digest，执行 `task runner:check`、`ISOLATION_NODE=1 task isolation` 和真实模式 `E2E_RUNSC=1 task e2e`。要求受控测试库、一次性账号、隔离测试节点，保留每次运行编号和实际结果。
3. 待验收两种语言的成功、异常、多文件、stdin、双流、退出码、停止子进程、超时、内存、CPU、进程、线程、磁盘、输出限额、网络隔离、跨运行不可见和缺失镜像。真实 Runner 崩溃与 API 重启组合演练需核对无重复执行、只回收归属资源和确认后才释放容量。
4. 通过上述检查前不开放不可信任务。后续按实测调整资源上限，评估工作台加载体积及多节点身份管理。
