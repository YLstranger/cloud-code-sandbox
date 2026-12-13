# Runner

见 [节点部署](../../../../docs/runtime.md)、[安全](../../../../docs/security.md)、[执行规则](../../../../docs/domain.md)。本目录负责 check、reap、正常接单。internal/runner 负责租约和编排，internal/runtime 管理 Docker API。

- 禁止在宿主执行用户代码、挂载宿主目录、透传密钥或降级隔离。无 runsc 必须拒绝接单。
- 禁止重复启动、直接重跑失联任务或全局清理。先核对平台标签和运行 ID，再停止、删除、确认释放。
- 根目录 task verify 和 task build 为基础检查。专用 Linux 测试节点依次运行 task images、task runner:check、ISOLATION_NODE=1 task isolation。Mock 不作为隔离结果。修改协议后运行 task generate，不手改生成文件。
