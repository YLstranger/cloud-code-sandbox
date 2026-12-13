# Web 工作台

- 产品流程见 [产品范围](../../docs/product.md) 和 [领域规则](../../docs/domain.md)，开发与发布见 [工程约定](../../docs/engineering.md)。
- `src/main.tsx` 维护会话边界，`workspaces.tsx` 管理列表，`studio.tsx` 编排保存与提交，`editor.tsx` 和 `files.tsx` 保存本地草稿，`events.ts` 和 `console.tsx` 恢复并展示运行记录。
- API 调用使用 `@sandbox/api-client` 的生成类型。先改 `contracts/openapi.yaml` 并从根目录运行 `task generate`，不得手改生成文件。浏览器只访问同源 `/api`，不得存放平台凭据或使用 Runner 接口。
- 当前代码必须先保存成功，再按返回的 revision 提交。冲突保留草稿。重跑只带旧 Run ID。不得根据网络断开、页面刷新或 lost 状态重跑代码。
- 只将日志和快照作为文本渲染。Monaco、Worker 和语法模块从本地包加载。禁止在浏览器或本机执行用户程序，禁止绕过隔离和所有权校验。
- 在仓库根目录运行 `pnpm --filter @sandbox/web dev`。完成前运行 `pnpm --filter @sandbox/web` 加 `typecheck`、`lint`、`test`、`build`、`e2e`，并执行 `task verify`。
- Playwright 默认访问本机 API 和无 Runner 的独立测试库。使用临时账号设置 `E2E_USER` 与 `E2E_PASSWORD`。如需覆盖可信浏览器测试服务，可指定 `E2E_BASE_URL`。修改开发代理时使用 `VITE_API_TARGET`。浏览器可通过 `pnpm --filter @sandbox/web exec playwright install chromium` 安装。
- `e2e/browser.spec.ts` 使用模拟响应，只验交互。`e2e/workflows.spec.ts` 使用真实 API，默认检查队列取消。仅在独立 runsc 测试节点上设置 `E2E_RUNSC=1` 验证程序输出。禁止将模拟响应、排队成功或取消成功计为隔离验收。
