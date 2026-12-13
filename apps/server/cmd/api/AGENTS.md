# API

见 [领域](../../../../docs/domain.md)、[安全](../../../../docs/security.md)、[工程](../../../../docs/engineering.md)。本目录负责配置、迁移、账号初始化和服务生命周期。HTTP 适配在 internal/platform/httpapi，业务在 identity、workspace 和 execution。

- 只信任会话 owner。内部节点请求单独认证，租约与终态条件检查不可省略。
- 不依赖 Docker 或 Runner 代码，不执行用户脚本。不得对失联任务重新排队。
- 从仓库根运行 task db:migrate、task users:init、task dev:api。变更协议先更新 OpenAPI 再 task generate，禁止手改生成文件。完成需通过 task verify 和独立测试库的 task integration。
