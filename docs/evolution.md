# 功能演化

接手一个功能时，可以先查看它首次出现的最小版本，再选择后续影响行为的修改。上方展示解决了什么问题，下方保留实际 Git 提交。选择一个阶段会突出关联提交，选择一次提交可以核对变更文件、增删行数、退出码和日志。

首个版本与其第一父提交比较。根提交使用空目录作基准。后续版本与上一个选定版本比较，二者之间的其他修改也会计入结果。阶段的区间累计是各次比较的增删行数之和。同一行多次修改时会重复计入。

## 建立分析

登录后选择项目，打开功能演化。填写标题、仓库地址和问题。项目所有者和开发者可以创建、检出、验证和清理。查看者可以读取本项目的记录。非成员访问返回 404。

使用同一账号的外部 Agent 也可以直接通过 `/mcp` 创建分析。工作台的 MCP 指引提供当前项目与分析的编号。管理 API 以 `/api/v1/projects/{projectID}/evolutions` 为入口，接口字段见 [OpenAPI](../api/openapi.yaml)。

| 操作 | MCP 工具 | 核对依据 |
| --- | --- | --- |
| 创建与选择 | create_evolution_run、list_evolution_runs、get_evolution_run | 项目、仓库、分析问题和来源 |
| 定位版本 | search_evolution_history | 提交编号、作者时间、摘要与改动 |
| 比较实现 | checkout_evolution_commit、inspect_evolution_commit | 单独检出的提交、文件内容和相对基准的差异 |
| 运行检查 | verify_evolution_commit | 实际命令、退出码、耗时与有长度限制的输出 |
| 保存阶段 | save_evolution_graph | 阶段顺序、说明和每项提交的归属 |
| 归还空间 | cleanup_evolution_checkouts | 清理本次临时检出，保留已保存的分析与验证结果 |

最小版本和阶段说明由分析者或其 Agent 选择。分析者应解释版本取舍，在相邻提交上运行同一项检查，交代首次出现和首次通过测试是否为同一版本。提交编号和差异由真实仓库核对。验证只反映所选命令在指定快照上的结果。

## 部署条件

管理服务需要 PostgreSQL、可写的 site_storage_directory 和 Git。镜像与临时工作目录由管理服务按项目和分析编号管理。默认接受 github.com、gitlab.com、bitbucket.org 和 codeberg.org 上无需认证的 HTTPS 仓库。管理员可在配置项 evolution_git_hosts 中增加完整的可信主机名。只在 development 环境支持带端口的回环 HTTP 测试仓库。禁止带凭据的地址，克隆不跟随重定向。

验证需要可访问的 Docker Engine。通过 Docker API 传送提交快照，验证容器只读访问 /workspace，不挂载宿主目录、Git 元数据和平台凭据。验证容器无网络，使用 1 核 CPU、512 MiB 内存、128 个进程和 256 MiB 临时目录。快照限制为 64 MiB 和 32000 个条目。执行时间默认为 60 秒，可指定 5 至 120 秒。每次输出最多保留 64 KiB。

支持的入口包括 node、npm、npx、yarn、go、make、git、python3 和 cargo。对应镜像按[固定摘要](../internal/evolution/verification.go)选择。依赖在线下载或要求改写源码的命令可能失败。运行记录中应保留失败结果。管理服务只应由受信任的项目成员使用，部署时还需限制 Docker Engine 的访问权限。

## 复验方法

使用已配置本地 Docker 的开发环境。在仓库根目录运行以下命令。

```sh
go test -race -count=1 -tags=integration -v ./internal/evolution
make web-check
make test-e2e
```

[浏览器验收](../tests/e2e/evolution.spec.mjs)在本机创建真实 Git 仓库，先通过 MCP 写入记录，再在桌面和手机中选择阶段和提交，核对验证输出及清理结果。可将带有 run、stage 或 commit 参数的页面地址分享给项目成员。
