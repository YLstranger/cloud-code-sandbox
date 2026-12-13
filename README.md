# 云栈 · cloud-code-sandbox

用 React 和 Go 实现的私有多文件代码工作台。用户在浏览器中保存代码，提交指定版本，查看标准输出、标准错误和历史快照。服务端由 API 和独立 Runner 构成，Go module 为 `example.com/cloud-code-sandbox/server`。

**当前验收范围**　Windows 已通过 Web、API、PostgreSQL、SSE 和队列测试。此机器没有可用的 Linux Docker + gVisor 执行节点，尚未证明两种语言的真实运行与隔离效果。没有节点时任务保持排队，可主动取消。系统不在宿主执行代码，也不提供模拟成功结果。接收不可信程序前请完成 [节点验收](docs/runtime.md)。

## 启动 Web 和 API

准备 Go 1.26 以上、Node.js 20.19 或兼容的 22.12 以上版本、pnpm 10.30.3、Task 3.55.0、PostgreSQL 16。仓库初次验证使用 Go 1.27.2、Node.js 20.19.0、PostgreSQL 16.15。pnpm 版本由根 package.json 固定。未安装工具时可使用以下命令，确保 Go bin 已加入 PATH。

```sh
corepack enable
go install github.com/go-task/task/v3/cmd/task@v3.55.0
```

从仓库根目录执行。当前 Windows 工作区另有已安装的 `bin/task.exe`，可以用 `.\bin\task.exe` 替代 `task`。

```sh
task setup
task env:init
task db:up
task db:migrate
task users:init
task dev
```

- `task setup` 按锁文件安装包，把 sqlc 和 oapi-codegen 安装到项目 bin 目录。`task env:init` 根据 [.env.example](.env.example) 生成带随机数据库口令与 Runner 令牌的本地 .env，遇到已有文件会停止。
- `task db:up` 需要 Docker Compose v2，默认仅在 127.0.0.1:55432 启动 PostgreSQL。**使用 Windows 本机 PostgreSQL 时可跳过 db:up**，将 .env 的 DATABASE_URL 设为有迁移权限的专用数据库连接。不要给开发或测试命令传生产库地址。
- `task users:init` 在单个事务创建 `alice` 和 `bob`，仅在首次初始化执行。未配置 `INITIAL_PASSWORD_1` 或 `INITIAL_PASSWORD_2` 时会分别生成强随机密码并只输出一次。也可预先通过环境设置各 12 至 72 字节的密码。已有同名账号会拒绝整个操作。无注册接口。
- 打开 [http://127.0.0.1:5173](http://127.0.0.1:5173)。默认 Origin 必须与地址完全匹配。Vite 仅代理 /api 到 127.0.0.1:8080。同机开发建议先用 alice 创建工作区，再换 bob 检查列表与详情隔离。
- [API 存活](http://127.0.0.1:8080/health/live) 和 [数据库就绪](http://127.0.0.1:8080/health/ready) 正常返回 204。若使用容器版 API，先迁移和初始化账号，再执行 `docker compose --env-file .env -f deploy/compose.yml --profile api up -d --build api` 与 `task dev:web`。不要同时启动第二个 API 占用同一端口。

## 接入受信节点

阅读 [专用 Linux Runner 部署与故障验收](docs/runtime.md)。执行节点只分发 Runner 专用配置。不得复制含数据库连接的 API 环境文件。准备受限内网 HTTPS 路由，使节点能访问 /internal/claim 和 /internal/report。公网不转发 /internal。节点设置 `API_URL`、`RUNNER_ID`、`RUNNER_TOKEN` 与 `RUNNER_CAPACITY`，身份和令牌与 API 匹配，两端模板限制一致。

在已安装并注册 runsc 的受控 Linux 测试节点准备镜像、自检并验收。最后一条只在测试节点设置 `TEST_DATABASE_URL` 后执行，正常 Runner 不需要数据库凭据。

```sh
task images
task runner:check
ISOLATION_NODE=1 task isolation
```

通过后，专用执行节点可用 `task runner:start` 启动，长期运行按 [systemd 说明](docs/runtime.md#systemd-托管) 安装 runner.service 和 reaper.timer。受信准备流程按 digest 拉取官方镜像。用户只能提交工作区文件、入口、修订号和一次性 stdin。

## 运行示例

创建 Python 工作区，新增 `helper.py`，内容为 `def greeting(name): return "Hello, " + name`。在 `main.py` 输入以下代码。

```python
from helper import greeting
print(greeting(input()))
```

在 Node.js 工作区可用 `main.js` 读取一次性输入。

```js
const name = require("node:fs").readFileSync(0, "utf8").trim()
console.log("Hello, " + name)
```

在工作台标准输入填入 `云栈` 并点击「运行当前代码」。节点正常时预期标准输出为 `Hello, 云栈`，退出码为 0。修改并保存入口后，从历史打开旧记录检查快照，再选择「按旧快照重跑」。上述为验收示例，真实运行结论以目标节点测试为准。

## 默认限制

|项目|首版策略|
|---|---|
|模板|Python 3.13.18 的 .py、Node.js 24.24.0 的 .js。固定镜像摘要，标准库与工作区文件，禁止联网和宿主挂载。|
|文本|最多 20 个 UTF-8 文件，单文件 64 KiB，总计 256 KiB，stdin 64 KiB。|
|执行|准备 12 秒，执行 10 秒，1 CPU，512 MiB 内存，无额外 swap，64 个进程或线程，32 MiB tmpfs。|
|输出|stdout 和 stderr 合计 1 MiB，超限停止并标记 output_limit。|
|容量|每用户最多并发 2、排队 10。单节点默认容量 2，API 上限 4。当前配置一个受信节点身份。|
|保留|已清理终态的快照与日志默认保留 7 天，保留幂等记录。工作区源码按用户保存与删除管理。|

## 检查与说明

- `task verify` 检查生成一致性、代码边界、格式、Go vet、前端类型与 lint，并运行常规测试。`task build` 产出 bin/api、bin/runner 与 apps/web/dist。Windows 二进制带 .exe。
- `task integration` 需要 `TEST_DATABASE_URL`。使用临时 schema。Playwright 需要正在运行的独立测试 API 和 `E2E_USER`、`E2E_PASSWORD`。使用 `task e2e`，只在已验证的独立执行环境设置 `E2E_RUNSC=1`。
- [产品与路线图](docs/product.md) · [领域模型](docs/domain.md) · [架构](docs/architecture.md) · [安全](docs/security.md) · [工程命令](docs/engineering.md) · [ADR](docs/adr/0001-mvp.md) · [实施进度和验收证据](docs/plans/mvp.md)
