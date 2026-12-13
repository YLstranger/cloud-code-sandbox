# cloud-code-sandbox

从 [README](README.md)、[阶段进度](docs/plans/mvp.md)、[架构](docs/architecture.md)、[领域](docs/domain.md)、[安全](docs/security.md)、[工程](docs/engineering.md) 开始。Web、API、Runner 的入口目录另有说明。

- Web 在 apps/web，API 与 Runner 在 apps/server/cmd 下独立构建。contracts 定协议，packages/api-client 提供类型客户端，deploy 与 sandbox-images 定部署和镜像。
- 禁止在宿主、浏览器或 API 执行用户代码，禁止放宽隔离绕过失败。不可绕过所有权校验。失联任务绝不直接重跑。Mock 只能验证测试协议。
- 保留他人改动。先变更契约或 migration，再运行 task generate。不得手改生成文件或修改已应用迁移。
- 用 task setup 安装工具。完成前执行 task verify、task build，涉及数据和 UI 时增加 task integration、task e2e。执行策略需在专用节点运行 task isolation。记录真实结果、跳过项与环境，更新对应文档。
