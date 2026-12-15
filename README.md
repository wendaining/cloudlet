# Cloudlet

**Cloudlet 让团队接着完成跨会话的 Agent 任务，并核实交付物。**

一个 Agent 开始生成构建报告，执行到一半电脑休眠。重启后，谁能接手？负责人已经回答过的问题，还需要再问一遍吗？Agent 说报告已经发布，访问者看见的究竟是哪一版？

Cloudlet 把原始要求、每次执行、人的答复和实际交付物放在同一项任务中。执行端失联后，服务按剩余恢复次数重新排队。获授权的执行端领取任务，读取上次进度。完成前，本机运行指定验收程序。交付单页预览时，服务还会请求实际站点，核对版本和内容。

[现场演示](docs/demo.md) · [工作台与 API](docs/workboard.md) · [本地执行端](docs/agent-runner.md) · [产品范围与验证依据](docs/roadmap.md)

## 什么时候用

| 团队遇到的情况 | 在 Cloudlet 中可以核对的结果 |
| --- | --- |
| 工作跨越多次会话 | 从任务轨迹查看中断、下一步、接手记录和完成依据 |
| 昨晚分派的工作还在排队 | 查看同名执行端最近联系的时间，按分派人定位任务和具体执行轮次 |
| 需要负责人选择方案 | 在收件箱答复，待处理的任务自动继续，原问题与选择一同保留 |
| 交接的规则后来有了新版本 | 打开任务引用的知识，核对当时交给 Agent 的原文和版本 |
| 昨天验收过的页面换了版本 | 找到需要重验的任务，重新访问站点，保留两次结果 |
| 同类错误反复出现 | 选一条纠正记录，从同一份文件运行两组提示词，下载各自的真实输出 |
| 新成员想理解一个功能最初如何实现 | 从[功能演化](docs/evolution.md)查看关键代码提交、所属阶段、变更文件与隔离验证记录 |
| 交付后还要持续复查 | 给目标安排复查周期，上一轮没有结束时保持一项在办工作 |

一次完成、结果容易当场检查的任务，直接使用本机工具更省事。跨人交接、等待决策或后续复查频繁时，持久记录才值得维护。

## 本地运行

准备 Git、Make、Go 1.27.5、Node.js 24 及以上版本、Docker Compose 和 ShellCheck。Windows 使用 WSL2。

```sh
make setup
make doctor
make dev
```

打开 <http://127.0.0.1:5173>，用本机 .env.local 中的开发账号登录，创建项目和第一项任务。默认管理 API 监听 8080，Gateway 监听 8081。

手动协作可以直接使用工作台。自动执行需要已登录的 Codex CLI 和一个受信任的 Git 工作目录。在另一个终端运行 `make build`，再按[连接说明](docs/agent-runner.md)启动执行端。选择本机验收程序，明确是否允许写文件。模型运行使用本机账号的额度。

按 Ctrl+C 或运行 `make dev-stop` 停止开发实例，保留数据库和持久化数据。配置与部署见[开发环境](docs/development.md)。

## 系统组成

Go 管理服务与 Gateway 在一台主机上运行。PostgreSQL 保存项目、执行权、任务活动和结果。工作台、CLI 和 MCP 调用同一管理 API。执行端在负责人选择的机器上工作，工作目录与验收命令留在本机。

项目还可以使用[站点发布](docs/workboard.md#站点验收与重验)、[容器](docs/containers.md)、[Workers 与 Durable Objects](docs/workers.md)、[浏览器会话](docs/development.md#本地启用-browser-run-管理-api)和[消息通知](docs/webhook.md)。各模块及入口见[架构](docs/architecture.md)。

## 开发与验证

```sh
make check
make container-check
```

检查使用真实 PostgreSQL、Docker、workerd、Chromium 和 HTTP 服务。调用付费模型的[本地 Codex 验证](docs/testing.md#本地-codex-执行端)单独运行。

[文档索引](docs/README.md) · [参与贡献](CONTRIBUTING.md) · [Agent 工作约定](AGENTS.md) · [Apache License 2.0](LICENSE)
