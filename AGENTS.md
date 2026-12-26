# Workbench Repository Agent Guide (`AGENTS.md`)

本仓库是 **Workbench Host Kernel**（`github.com/tp-life/workbench` + `@workbench/sdk` / `@workbench/ui` / `@workbench/shell`），是一个**零业务耦合、支持白标化**的 Go + React/Tailwind CSS v4 单二进制工作台内核。

---

## 1. 仓库开发与内核边界铁律（修改本仓库必读）

1. **零业务耦合与内核边界守卫（强制）**：
   - 本仓库所有 Go 包与 `packages/` 前端包**严禁**引入任何特定下游发行版（如 `dashbord`）的内部包或泄漏具体业务标识符。
   - 修改内核代码后必须运行 `node scripts/check-kernel-boundary.mjs`（或 `make check-boundary`）验证零泄漏，且 Blank Host SPA（`webui/dist/assets`）gzip 体积不超过 **260 KiB**。
2. **依赖精简原则**：
   - 核心 `go.mod` 保持纯 Go（`CGO_ENABLED=0`），不引入重型第三方 LLM SDK；Anthropic/Claude 保持在独立子模块 `ai/anthropic/go.mod`。
   - 前端重量级可选能力保持在独立子入口：`@workbench/ui/markdown`、`@workbench/ui/datetime`、`@workbench/shell/settings`、`@workbench/shell/reading`。
3. **测试与验证命令**：
   - 全量 Go 测试：`make test-all`（等价于 `go test ./...` + `cd ai/anthropic && go test ./...` + `cd examples/starter-app && go test ./...`）。
   - 边界与体积校验：`make check-boundary`。
   - 构建前端包与 Blank Host：`make build-packages`、`make build-web`、`make build-host`（本地无 `node_modules` 时可传 `WORKBENCH_NODE_ROOT=<path-to-consumer-web>`）。
4. **同步与存储契约修改注意**：
   - 修改 `store` 迁移逻辑时必须保持 `<module_id>_*` 命名空间校验、`ErrModuleSchemaTooNew` 降级守卫与 `CacheUpSQL` 幂等提交语意。
   - 修改 `syncer` 引擎时不得向同步引擎中写入任何具体业务模块名（引擎只通过 `syncer.Notice` 向宿主上报通用通知）。

---

## 2. 业务项目接入 Workbench 文档导航

如果你正在帮助用户基于 Workbench 构建或扩展业务应用，请直接查阅 [docs/README.md](./docs/README.md) 及以下专题文档：

- **AI Coding Agent 速查与铁律清单**：[docs/ai-agent-guide.md](./docs/ai-agent-guide.md)（可直接复制到下游业务仓库）
- **10 分钟快速上手**：[docs/01-quickstart.md](./docs/01-quickstart.md)
- **应用启动、模块自注册与宿主定制**：[docs/02-app-and-host.md](./docs/02-app-and-host.md)
- **模块声明与互相接入（Broker / ExtensionPoint / Slots）**：[docs/03-module-interop.md](./docs/03-module-interop.md)
- **UI 组件库与 Shell 能力（Tokens / 首页双登记 / 设置中心）**：[docs/04-ui-and-shell.md](./docs/04-ui-and-shell.md)
- **AI 全栈接入与能力暴露**：[docs/05-ai-integration.md](./docs/05-ai-integration.md)
- **数据存储、缓存迁移与多端 E2EE 同步**：[docs/06-data-and-sync.md](./docs/06-data-and-sync.md)
- **插件体系与受管外部连接器**：[docs/07-extensions-and-connectors.md](./docs/07-extensions-and-connectors.md)
- **测试、打包与生产发行版实践**：[docs/08-testing-and-distribution.md](./docs/08-testing-and-distribution.md)
