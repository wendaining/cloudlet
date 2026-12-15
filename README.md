# Cloudlet

Cloudlet 是一台服务器就能运行的 **Agentic Serverless 平台**。项目的核心目标是让 AI Agent 使用与管理控制台相同的 API，自主完成部署与验证。

平台计划统一管理 Workers、Durable Objects、Containers 和 Browser Run。Agent 可以在同一工作流程中发布 Worker、按需启动容器，再用独立浏览器访问部署地址并验证结果。

项目使用 Go 模块化单体架构，执行环境复用成熟运行时。开发通过 Issue、负责人、PR 审查和自动化验证组织。

后端选用 Gin、GORM 和 PostgreSQL，管理界面选用 React、TypeScript、Vite 和 Ant Design。完整文档从 [文档索引](docs/README.md) 进入。

## 当前能力

| 模块 | 当前状态 |
| --- | --- |
| [任务协作](docs/workboard.md) | 管理 API、CLI 与 MCP 共享任务、依赖、检查项、决策、收件箱、目标评审与知识库 |
| 管理 API | 健康检查、构建信息、账号登录、持久化会话、项目与成员角色、项目容量查询与额度调整、容器创建、更新环境变量与启动参数、取消尚未就绪的启动、查询实际状态与最近操作、日志读取与流式跟随、停止、再次启动、删除、可写数据卷与只读共享卷 |
| [Webhook](docs/webhook.md) | 项目失败事件的 HTTPS 签名通知、重试与投递历史 |
| 管理界面 | 项目任务板、执行轨迹、收件箱、验收、目标、知识库和项目工具，使用同一管理 API |
| 本地开发 | 环境检查、数据库初始化、Go 与前端热更新、多实例与完整停止 |
| Gateway | 静态与数据库持久化动态路由、HTTP 转发和上游错误响应 |
| CLI | 查询客户端版本、检查 API 健康状态、列出和查看可访问项目 |
| Containers | Docker Engine 镜像摘要准备与容器生命周期适配器，按归属标签创建、启动、观测、停止和删除容器，按项目创建隔离 bridge 网络并校验网络归属，支持回环端口与内部网络端点、有期限的 HTTP 就绪探测，并报告 CPU、内存、PIDs 与文件句柄限制的宿主支持范围；通过管理 API 创建真实容器并声明可写数据卷或引用同项目源容器的只读卷，就绪后经 Gateway 访问，支持更新环境变量与启动参数（新执行就绪后切换并停止旧执行）、停止、再次启动读取原数据、控制器重启接管原容器、启动时报告缺少资源记录的遗留容器并隔离其路由、订阅 Docker 事件更新执行观测状态并在断线后对账、按有限次数与时间窗在后台自动恢复异常退出的容器、查询 Docker 观测的实际状态与容器最近一次操作、取消尚未就绪的启动并确认清理释放容量、读取有上限的 stdout/stderr 日志并流式跟随、断开后释放连接和删除后释放容器与卷 |
| 容量预留 | 主机与项目额度事务预留、执行标识与容器归属及容器 ID 绑定、确认释放、占用查询与项目额度调整 |
| Workers | 通过管理 API 发布无状态 Worker，保存不可变版本和绑定清单，支持历史版本恢复并经 Gateway 访问 |
| Durable Objects | workerd 原生 SQLite 绑定，支持对象隔离与重启后的持久化 |
| Browser Run | 通过管理 API 创建浏览器会话、导航、读取控制台与关闭会话，支持回收到期会话 |
| 协作与交付 | Issue 表单、标签、PR 检查、Agent 交接、CI、镜像交付与版本发布 |

## 本地运行

需要 Go 1.27.5、Node.js 24 及以上版本、Docker Compose、Git、Make 和 ShellCheck。Windows 成员在 WSL2 中开发。

```sh
make setup
make doctor
make dev
```

打开 <http://127.0.0.1:5173>。开发账号与密码由 make setup 生成，保存在本机 .env.local。Go、Vite 在本机运行，PostgreSQL 使用本机容器。

退出时按 Ctrl+C，或在另一个终端执行：

```sh
make dev-stop
```

停止操作保留数据库与持久化数据。管理 API 默认监听 8080，Gateway 默认监听 8081。多实例、调试、迁移与数据重置见 [开发环境](docs/development.md)。

```sh
make check
```

完整检查使用真实 PostgreSQL、HTTP 和 Chromium。容器构建检查使用 make container-check，具体范围见 [测试说明](docs/testing.md)。

Worker 的配置、发布接口与验收步骤见 [Worker 发布](docs/workers.md)。容器创建、配置更新、取消尚未就绪的启动、停止、再次启动、删除、重启接管、遗留容器报告、公开访问与失败清理见 [容器生命周期与公开访问](docs/containers.md)。

## 参与开发

从 [CONTRIBUTING.md](CONTRIBUTING.md) 开始。Agent 执行任务前阅读 [AGENTS.md](AGENTS.md)。

## 许可证

采用 [Apache License 2.0](LICENSE)。
