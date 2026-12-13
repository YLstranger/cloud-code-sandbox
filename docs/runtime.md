# Linux Runner 部署与验收

## 节点要求

使用独立、可重建的 Linux 执行节点，安装 systemd、可用本地 socket `/var/run/docker.sock` 的 Docker Engine，以及 [按官方流程安装并注册](https://gvisor.dev/docs/user_guide/install/) 的 gVisor。锁定并记录节点上已审核的版本、安装包校验值、CPU 架构和内核。Docker 需兼容 Engine API v1.47、local 日志驱动以及 CPU 配额、内存、swap、PID 控制器。不得把 Docker TCP 端口或远程 daemon 地址交给任务。

`docker info` 的 runtimes 中须有 `runsc`，对应可执行文件名 `runsc` 或 shim 类型 `io.containerd.runsc.v1`。启动两种镜像的探针还确认 gVisor 内核标识。当前上游 [release 后缀](https://github.com/google/gvisor/blob/master/pkg/sentry/kernel/version/version.go) 为 `-gvisor`，[部分旧版](https://github.com/google/gvisor/blob/release-20250106.0/pkg/sentry/syscalls/linux/linux64.go) 的内核版本字符串为 `#1 SMP Sun Jan 10 15:06:54 PST 2016`。新版本若改变标识，需核对上游及隔离测试后再更新允许列表。不能靠修改 Docker runtime 名称伪装支持。

## 镜像准备

| 模板 | 核实来源 | 固定索引 |
| --- | --- | --- |
| Python 3.13.18 | [官方 3.13-slim-bookworm](https://github.com/docker-library/repo-info/blob/master/repos/python/remote/3.13-slim-bookworm.md) | [image.lock](../sandbox-images/python/image.lock) |
| Node.js 24.24.0 | [官方 24-bookworm-slim](https://github.com/docker-library/repo-info/blob/master/repos/node/remote/24-bookworm-slim.md) | [image.lock](../sandbox-images/node/image.lock) |

2026-12-13 核对上游索引及版本。引用页面会随标签更新，实际拉取使用仓库记录的 OCI digest。平台使用原始官方镜像与嵌入 Runner 二进制的固定引导程序，避免为每个项目构建镜像。只有受信准备人员可以提前拉取。API 和 Runner 的 `internal/catalog` 与两个 lock 文件由测试对照。升级时同步审核 digest、解释器版本、引导程序、API 与执行节点，排空旧任务后再部署。已不在允许列表中的旧策略或镜像不能自动换成新的运行。

在干净的目标节点从仓库根目录执行。若在可信构建机编译，将同架构二进制和配置文件通过受控通道交付到节点。

```bash
docker --host unix:///var/run/docker.sock version
docker --host unix:///var/run/docker.sock info
runsc --version
bash scripts/images.sh
(cd apps/server && CGO_ENABLED=0 go build -trimpath -o ../../bin/runner ./cmd/runner)
./bin/runner check
```

`check` 会查询引擎、核实两个本地镜像、在强制 runsc 模式下启动版本和 stdin/stdout 探针并删除实例。普通启动也执行该检查。镜像缺失或资源控制不可用时进程失败，禁止跳过自检。`check` 不接触数据库、不使用 Runner 令牌。

## 运行策略

| API 和 Runner 同名配置 | 默认值 | 接受范围 |
| --- | --- | --- |
| `SANDBOX_SECONDS` | 10 | 1 至 10 秒 |
| `SANDBOX_CPUS` | 1 | 本版固定 1 |
| `SANDBOX_MEMORY_MIB` | 512 | 128 至 512 MiB，内存加 swap 总额等于内存上限 |
| `SANDBOX_PIDS` | 64 | 32 至 64，另设 nproc、nofile、core 上限 |
| `SANDBOX_DISK_MIB` | 32 | 2 至 32 MiB，tmpfs 最多 2048 个 inode |
| `SANDBOX_OUTPUT_BYTES` | 1048576 | 1024 至 1048576，合计 stdout 与 stderr |

模板不匹配时拒绝启动用户程序。每次创建名为 `ccs-run-<UUID>` 的容器，标记任务及平台归属。Docker 只接收固定 argv，先连接 stdin 再启动。引导程序通过 attach 接收一次性 JSON，在 `/tmp/project` 写入文件，在匿名或已 unlink 的文件中准备 stdin。Runner 从 attach 和日志回读都确认随机就绪标记后，才允许执行入口。Python 直接 exec，Node.js 用固定路径启动子进程，两者都只继承显式环境，stdin 可读至 EOF。用户代码不会落到宿主工作区。输出通过 Docker 非 TTY 帧区分流，Docker 的 local 日志轮转为每实例 2 × 8 MiB，用于运行时回读。用户可保存的输出受上表更低的总量上限约束。

Runner 准备阶段限 12 秒，允许实际执行后按快照计时。容器 PID 1 为 `/usr/bin/timeout`，从容器启动按执行时限加 2 秒设置独立保护。即使 Runner 异常退出，超时也会强杀解释器或引导进程，PID 1 结束后由运行时终止整个 PID 命名空间。内核或 daemon 卡死时该机制不能保证及时回收。平台另有独立定时清理，严禁全局 prune。出现不确定的启动结果时，按名称及标签检查现有实例，绝不再次调用 start。

## 受控测试节点验收

仅在预留资源并隔离网络的测试节点执行。先停止普通接单，使用默认限制，避免干扰其他运行。测试不依赖公开服务，不允许在 API 宿主或开发机做压力试验。

```bash
cd apps/server
SANDBOX_ISOLATION_TEST=1 go test -count=1 -timeout 180s -run '^TestRunsc$' -v ./internal/runtime
```

测试有 150 秒总上下文、每次 20 秒及独立清理期限。包含两种语言的多文件、UTF-8 输入、输出分流、指定退出码、异常和拒绝二次启动。另覆盖非 root、只读根、无 Docker socket、无额外网卡、到保留网段和元数据地址的连接失败、回环控制面 / PostgreSQL / 另一实例不可达、文件不共享、取消带子进程的任务、新客户端发现并回收、CPU、内存、进程、线程、临时盘、超量输出、超时和缺失镜像。网络检查不向真实生产服务发送请求。

上面的命令单独验证 provider。要连同真实 HTTP、PostgreSQL、Runner、SSE 测试一起运行，可在仓库根目录配置独立测试库 `TEST_DATABASE_URL` 后执行 `ISOLATION_NODE=1 task isolation`。只给测试进程临时库连接信息，生产 Runner 不持有数据库凭据。另需在同一受控环境执行浏览器全流程测试，观察运行状态、截断、配额回收、日志续传和故障恢复。测试过程中可通过以下只读命令核对有归属标签的实例。若停止 Runner 做失联演练，保留 reaper.timer，观察相同任务始终只有一个实例，原节点重启后不自动重跑。记录每次测试的超时时限、任务 ID 和终态，故障演练不得影响其他租户。

```bash
docker --host unix:///var/run/docker.sock ps -a --filter label=io.cloud-code-sandbox.managed=v1
```

## systemd 托管

先验证节点，再启用接单。以下命令假设专用节点上没有同名用户、服务、文件或其他工作负载。安装前核对现状，已有部署请按变更流程升级。服务用户仅在进程运行时由 systemd 加入 docker 附加组。

```bash
sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin sandbox-runner
sudo install -D -o root -g root -m 0755 bin/runner /opt/sandbox/runner
sudo install -d -o root -g root -m 0700 /etc/sandbox
sudo install -m 0644 deploy/runner.service deploy/reaper.service deploy/reaper.timer /etc/systemd/system/
```

通过机密配置管理写入 `/etc/sandbox/runner.env`，属主 root，权限 0600。每行一个 `KEY=value`，不写 shell 命令。只写下列键以及需要变更的 `SANDBOX_*`。不要复制 API 的完整环境。

| 键 | 设置 |
| --- | --- |
| `API_URL` | 内部 HTTPS 地址，只含协议、主机和可选端口，无尾斜杠。仅本机调试可用 HTTP 回环。 |
| `RUNNER_ID` | 固定节点标识，须与 API 端一致。 |
| `RUNNER_TOKEN` | 受控生成并通过保密通道与 API 配对，例如用 `openssl rand -hex 32` 生成。 |
| `RUNNER_CAPACITY` | 并行槽位，默认 2，可设 1 至 64，实际还受 API 上限和节点物理资源约束。 |

```bash
sudo systemd-analyze verify /etc/systemd/system/runner.service /etc/systemd/system/reaper.service /etc/systemd/system/reaper.timer
sudo systemctl daemon-reload
sudo systemctl enable --now reaper.timer runner.service
sudo systemctl status runner.service reaper.timer
sudo journalctl -u runner.service -u reaper.service --since "10 minutes ago"
```

定时器开机 30 秒后启动，此后每分钟检查一次。`runner reap` 不加载 Runner 环境文件，不访问 API，只核对超过 90 秒且确属本平台的实例，先停止再删除。回收失败时保留任务容量，排查 socket、Docker、runsc 及控制面，恢复原节点后再核对数据库清理确认。禁止直接改库归还容量。

## 当前验证情况

已完成 Windows 单元测试、引导程序语法检查、Linux amd64 交叉编译和 WSL 下 Docker 缺失时拒绝启动的验证。WSL 的 systemd 249 仅对替换了可执行文件位置的临时单元副本完成静态检查，Windows 挂载的文件权限有警告。未安装或启动 systemd 服务。当前没有带 Docker 和 runsc 的受控执行节点，真实镜像拉取、执行与隔离压力测试仍待验收。
