# 工程约定

## 日常开发

在根目录使用 Task 3.55.0。配置从环境和被 Git 忽略的 .env 读取。`task setup` 安装 pnpm 锁定依赖、Go 依赖、oapi-codegen v2.9.0 和 sqlc v1.31.1。编译工具会下载较多 Go 包，首次执行需能访问依赖源。已提交的生成物可直接参与编译。

|命令|作用|
|---|---|
|task env:init / db:up|首次生成随机开发凭据，按需启动本地 PostgreSQL。|
|task db:migrate / users:init|运行内嵌 goose 正向迁移，受控创建测试账号。|
|task dev / dev:web / dev:api|同时或单独启动本地 Web、API。|
|task build|构建独立 API、Runner 以及静态站点。|
|task fmt / generate|修改源码格式或重建生成物。|
|task lint / test / verify|静态检查、测试及合并检查。verify 不修复源码。|
|task integration / e2e|数据库和浏览器检查，需环境变量。|
|task images / runner:check / runner:start|固定摘要镜像准备、执行能力探针、独立启动。|
|task runner:reap / isolation|核对过期实例，或在受控测试节点执行真实负测。|

## 变更顺序

1. 修改前核对 Git 状态和目录内 AGENTS.md。只提交与任务相关的变更，不覆盖未提交的用户工作。使用独立分支与小提交，提交信息说明影响范围。
2. 新增或修改请求、返回和事件时先更新 contracts/openapi.yaml。保持客户端与服务端兼容，内部消息也要同步。OpenAPI 生成 Go 模型，Gin 负责路由与严格输入检查。浏览器客户端自动加 CSRF 请求头。不要手改 types.gen.go、internal/platform/db 和 generated.ts。
3. 数据库变更新增递增编号的 goose SQL 迁移，包含 Up、Down，先在独立测试库演练。已发布迁移不可重写。身份查询在 queries 维护，sqlc 生成 pgx 接口。直接 pgx 事务用参数传值。
4. 执行 `task generate`、`task fmt`，检查差异，再执行 `task verify` 和 `task build`。检查脚本比较 OpenAPI 生成输出，用 sqlc diff 校验查询，检查 Go 依赖树，阻止 API 引入 Runner 或 Runner 引入数据库。不得在业务层引入宿主命令执行。
5. 结构变更更新目录文档与 ADR。PR 写明数据迁移、兼容性、实际测试和跳过项，CI 使用临时 PostgreSQL、竞态检测和 Chromium 浏览器。签发生产凭据、推送和公网部署均需单独安排。

## 测试分层

- 常规 Go 用例验证路径、模板、HTTP 协议、Docker 帧、状态机和不确定启动。测试替身仅存在于测试。Vitest 验证前端纯逻辑，Playwright 的 browser.spec.ts 标注模拟响应。
- `TEST_DATABASE_URL` 指向具备 CREATE SCHEMA 权限的专用 PostgreSQL。执行 `task integration`，每项创建独立 schema 并应用迁移，结束仅清理自身 schema。竞态检查在 apps/server 使用 `go test -race -count=1 -timeout 120s ./...`，需要支持 race 的 Go 和 C 编译器。
- 使用独立 API 和临时账号，设置 E2E_USER、E2E_PASSWORD。通过 `pnpm --filter @sandbox/web exec playwright install chromium` 安装浏览器。Windows 有系统 Chrome 时默认使用 Chrome。测试默认启动 Vite，API 监听 127.0.0.1:8080。若指定 E2E_BASE_URL，需已有可信的同源站点。运行 `task e2e`。默认无 Runner 的 workflows.spec.ts 验证排队取消及快照。连接已经验收的测试节点时开启 E2E_RUNSC=1，验证真实多文件程序结果。
- 实际隔离用例有超时，必须在独立 Linux 节点显式配置 ISOLATION_NODE=1 和 TEST_DATABASE_URL 后才可运行 `task isolation`。普通 PR CI 不持有执行节点凭据，不连接 Docker。详细范围见 [节点手册](runtime.md)。

## 发布和回退

按锁文件构建不可变产物，备份数据库，确认迁移可兼容当前及前一个版本。先演练迁移和恢复，再更新 API 和 Web。升级运行模板前暂停接单并排空待处理任务，记录镜像 digest，重新验证 node 与 python 探针和受限资源。按节点记录心跳、排队和清理积压。回退优先恢复兼容的应用二进制与配置，数据库回退需先确认数据影响。禁止通过删除任务、修改终态、重置租约、关掉 runsc 或清理全部 Docker 资源解决发布故障。
