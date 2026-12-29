# 技术栈

本文明确各模块采用的技术与使用边界。技术选型作为实现依据，依赖随对应模块接入。当前已实现的能力见 [README](../README.md)。

本地开发使用每位成员电脑上的 PostgreSQL 容器，Go 与 Vite 在本机运行。服务器通过 Compose 部署相同技术的服务与数据库。连接地址、账户与数据卷的约定见 [本地开发与服务器部署](development.md)。

资源身份、不可变部署、数据归属与运行状态遵循 [平台设计](platform-design.md)。执行单元、DO 所有权和兼容范围遵循 [执行环境设计](runtime-design.md)。

## 后端与数据

| 部分 | 技术 | 职责 |
| --- | --- | --- |
| 核心服务 | Go | 管理 API、资源生命周期、运行时编排与 CLI |
| 管理 HTTP API | Gin | 路由、参数校验、认证与权限中间件、统一响应 |
| Gateway | net/http、httputil.ReverseProxy | HTTP 转发、连接管理与请求路由 |
| 元数据库 | PostgreSQL | 用户、资源、部署版本、路由配置与生命周期状态 |
| 数据访问 | GORM、gorm.io/driver/postgres | 元数据模型、查询、关联和事务 |
| 数据库迁移 | goose、SQL 迁移文件 | 按版本管理表结构、索引和数据变更 |
| 日志 | log/slog | 结构化 JSON 日志 |
| 登录会话 | SCS、PostgreSQL session store、bcrypt | 会话持久化、实例 Cookie 和密码校验 |

Gin 提供管理 API 所需的路由分组、参数校验和中间件。管理请求、业务逻辑、数据库访问分别放在各自模块中，业务方法接收 context.Context。HTTP 参数类型与数据库模型分别定义。

GORM 管理 PostgreSQL 中的平台元数据。查询传递请求上下文，多表变更通过事务完成。数据库变更写入 migrations 目录中的 SQL 文件，由 goose 显式执行。服务启动时验证连接与所需的数据库版本，初始化失败时终止启动。

代码包、配置与导出的文件放在平台本地产物目录，PostgreSQL 保存摘要与引用。DO SQLite 由 workerd 持有独立持久化数据卷。平台结构迁移与 DO 迁移分别管理。

## 管理界面

| 部分 | 技术 | 职责 |
| --- | --- | --- |
| 页面框架 | React、TypeScript | 管理页面与组件，启用 TypeScript strict |
| 开发与构建 | Vite | 开发服务器、热更新与静态产物构建 |
| 页面路由 | React Router Declarative Mode | 页面切换、资源详情路径与 URL 参数 |
| UI 组件 | Ant Design、Lucide React | 表格、表单、导航、图标、对话框和状态反馈 |
| 任务依赖图 | React Flow、Dagre | 按前置关系布局任务，提供缩放、平移和任务详情入口 |
| 任务组导入 | Zod、Dagre | 校验本地 JSON 的字段、执行端和依赖关系 |
| 样式 | Ant Design 主题配置、CSS Modules、Fontsource | 工作台主题、局部样式和本地 Manrope 字体 |
| 服务端数据 | TanStack Query | 查询、缓存、变更请求与刷新 |
| API 客户端 | openapi-typescript、openapi-fetch | 生成接口类型，执行具有类型约束的 HTTP 请求 |
| 代码检查 | TypeScript、ESLint、Prettier | 类型、代码规则和格式检查 |

管理界面采用浏览器端 SPA，构建产物为静态文件。TanStack Query 管理服务端数据，组件状态管理本地交互。登录页使用浏览器原生表单和输入校验。会话有效后加载工作台、React Router 和 Ant Design 主题。工作台表单使用 Ant Design Form。

项目列表和各工作页面按路由加载。用户打开执行端连接窗口、验收页签或资源页签时，浏览器再请求连接表单、对照评测或任务资源组件。

请求统一经过 API 客户端。查询与变更请求关闭自动重试，错误交给调用方处理并展示。开发时由 Vite 代理管理 API，部署时由独立 Nginx 镜像提供静态文件并代理 API，页面路由使用 index.html 入口。

## 接口契约

管理 API 使用 REST 与 JSON，接口定义采用 OpenAPI 3.1，存放在 api/openapi.yaml。资源请求、响应、错误结构与认证要求在契约中声明。

Go 使用 oapi-codegen 生成接口类型、Gin 服务端接口与客户端代码。pkg/client 提供业务调用方法，CLI 和 MCP 通过该客户端访问管理 API。前端通过 openapi-typescript 生成类型，并由 openapi-fetch 发起请求。

契约变化与调用方更改在同一项任务中验证。生成文件随实现提交，CI 执行生成一致性检查。

## 执行环境与接入

| 模块 | 技术 | 职责 |
| --- | --- | --- |
| Workers | workerd | 执行部署后的 JavaScript Worker |
| Worker 构建 | esbuild、TypeScript | 打包为 JavaScript ES Module，使用 tsc 检查 TypeScript 类型 |
| Durable Objects | workerd Durable Objects、SQLite | 对象绑定、运行时状态与持久化 |
| Containers | Docker Engine、官方 Go SDK | 镜像、容器生命周期与资源配额 |
| Browser Run | Node.js、TypeScript、Playwright、Chromium | 在受管理容器中执行浏览器会话 |
| 任务协作 | PostgreSQL、GORM、MCP Go SDK、jsonschema-go | 事务内记录任务与活动，按 OpenAPI 生成类型推导工具参数，UUID 使用字符串 |
| 本地执行端 | Codex CLI、Git worktree、os/exec、x/term、x/sync/errgroup | 任务隔离、并发领取、结构化执行事件、本地密码输入、独立进程验收和前置版本合并 |
| CLI | Go、Cobra | 命令、参数与共享 API 客户端 |
| Agent 接口 | 官方 MCP Go SDK | 将管理 API 操作暴露为 MCP 工具 |
| 单机部署 | Docker、Docker Compose | 部署管理服务、PostgreSQL 与所需运行环境 |

Durable Objects 的 SQLite 存储由 workerd 管理。Browser Run 复用容器模块创建、限制和回收资源，Go 管理服务通过内部接口控制浏览器会话。Playwright 与浏览器镜像使用对应版本。

项目的 workerd 容器承载其 Worker 与 DO，每个用户容器和浏览器会话拥有独立执行实例。Go 重启后通过元数据与实际观测重新接管。运行时版本、原生能力和资源限制经过验证后记录，要求未支持能力的部署返回错误。

首个无状态 Worker 使用共享管理 API 发布。`pkg/client.PublishWorker` 调用生成的接口客户端，保留会话认证与重定向拒绝，提供 95 秒请求上限以涵盖发布和失败清理。`GetWorkerDeployment` 读取同一版本、执行与操作结果。模块与配置通过标准库 `archive/tar` 和 Docker Engine 的文件复制接口提供给容器，并以只读文件权限安装。

现有 Worker 以原域名发布时，可传入 `stage: true` 使新版本在 `ready` 状态等待。每个 Worker 同时保留一个候选版本，候选执行占用项目和主机容量。调用 `pkg/client.ActivateWorkerDeployment` 可以激活候选版本。活动版本与路由目标在同一事务更新，Gateway 更新后，新请求使用新版本。旧请求最多有 15 秒完成，随后停止旧容器并释放容量。查询旧版本会显示 `retired` 和执行停止状态。如果路由切换已提交但收尾失败，重新提交同一版本的激活请求会继续收尾并返回原操作。

CLI 使用 `cloudlet projects list` 列出当前会话可访问的项目，使用 `cloudlet projects get <project-id>` 查看单个项目。管理 API 地址通过项目命令的 `--endpoint` 配置；现有会话 Cookie 通过 `--cookie` 或 `CLOUDLET_COOKIE` 提供。默认表格输出适合终端阅读，`--output json` 输出供脚本处理的 JSON。项目查询复用 `pkg/client` 的生成 API 客户端，并由服务端执行项目访问控制。管理 API 客户端不跟随重定向，避免将会话 Cookie 转发至其他地址；健康检查保留原有行为。

可以通过环境变量传入实例 Cookie，避免把会话值放入命令历史：

```sh
export CLOUDLET_COOKIE='cloudlet_dev_session=<session-value>'
cloudlet projects list --output json
```

## 工程与验证

Go 版本由 go.mod 指定。前端、浏览器模块与仓库工具使用 Node.js 24 LTS 和 npm。Go 依赖由 go.mod、go.sum 锁定，JavaScript 依赖由各工程的 package.json、package-lock.json 锁定。

根目录 package.json 管理协作与文档工具。前端工程放在 web 目录，浏览器运行环境放在 runtimes/browser 目录，各自管理依赖与构建配置。新增工程同步声明对应的 CI 检查范围。

| 验证范围 | 技术与要求 |
| --- | --- |
| Go 行为与 HTTP 接口 | Go testing、httptest，使用真实 HTTP 服务并启用 race detector |
| 数据库集成 | Testcontainers for Go，运行真实 PostgreSQL 并执行迁移 |
| 前端逻辑 | Vitest，验证纯函数、执行时间计算、事件分组与状态处理 |
| 页面与用户流程 | Playwright Test，使用真实浏览器、管理 API 与数据库，站点测试由 fflate 生成 ZIP |
| 前端构建 | TypeScript、ESLint、Prettier、Vite build |
| 运行环境 | 使用实际 workerd、Docker 与 Chromium 验证部署和资源回收 |

依赖精确版本在接入时写入对应依赖文件，容器镜像锁定 digest。库的调用方式以所锁定版本的官方文档为依据。

## 官方资料

| 范围 | 资料 |
| --- | --- |
| 管理 API 与数据库 | [Gin](https://gin-gonic.com/en/docs/)、[GORM](https://gorm.io/docs/)、[goose](https://pressly.github.io/goose/) |
| 页面与交互 | [React](https://react.dev/learn/build-a-react-app-from-scratch)、[Ant Design 与 Vite](https://ant.design/docs/react/use-with-vite/)、[React Router](https://reactrouter.com/start/modes)、[TanStack Query](https://tanstack.com/query/latest/docs/framework/react/overview) |
| 接口生成 | [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen)、[openapi-typescript](https://openapi-ts.dev/introduction)、[openapi-fetch](https://openapi-ts.dev/openapi-fetch/) |
| 执行与测试 | [workerd](https://github.com/cloudflare/workerd)、[Playwright 容器](https://playwright.dev/docs/docker)、[Testcontainers for Go](https://github.com/testcontainers/testcontainers-go)、[MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) |
