# 双机投票页协作与验收

两个执行端从同一提交出发，分别制作校园夜跑投票页。每个主 Agent 在自己的机器上分配子任务。两个页面共用按任务组编号区分的投票接口。

## 准备任务组

使用专门的项目和演示仓库。管理 API 需要启用 Worker、Durable Objects 和 Browser Run。登录方式见[本地执行端](agent-runner.md)。用实例账号的有效会话设置 `CLOUDLET_COOKIE`，本机回环入口或受保护的 HTTPS 入口使用 `ENDPOINT`。会话只交给受信任的工具。

在仓库根目录运行以下命令。脚本创建项目，部署[计票 Worker](../examples/vote/counter.mjs)，按[投票任务组](vote-plan.json)创建暂停的任务组。输出包括项目编号、任务组编号和网页路径。再次演示时，把已部署计票 Worker 的项目编号作为第二个参数，可以创建独立的新投票。

```sh
node scripts/prepare-vote.mjs "$ENDPOINT"
```

把[起始页](../examples/vote/public/index.html)放在演示仓库的 `public/index.html` 并提交。两台机器分别克隆这份仓库，核对完整提交编号。每个执行端的名称绑定在本机选定的工作空间，任务组中指定的是这个名称。只有执行端操作者决定本机路径和可提交的目录。

```sh
bin/cloudlet agent watch --endpoint "$ENDPOINT" --project "$PROJECT" \
  --plan "$PLAN" --name mac --workspace "$CHECKOUT" --worktrees "$TREES" \
  --team --archive-dir public --sandbox workspace-write \
  -- node -e 'const page = require("node:fs").readFileSync("public/index.html", "utf8"); if (!page.includes("投票支持")) throw Error("请保留投票按钮文案")'
```

在 homelab 使用 `--name homelab` 和下文的隔离参数。启动时明确指定 `--workspace-reader 成员UUID`，可以授权该成员读取本任务的源码和子任务记录。可以重复指定。未指定时，仅提交者可以查看。执行端下次写入时同步对应任务的读者名单。移除项目成员会撤销其访问权。不要把凭据、私人数据、未授权的文件或服务地址写入任务和程序输出。

## 现场操作

| 时间 | 看板操作 | 现场核对 |
| --- | --- | --- |
| 0 至 2 分钟 | 核对成员认领、两台机器的最近联系和共同起点。启动准备好的任务组。 | 两个执行端分别领取任务。 |
| 2 至 5 分钟 | 展开父卡片，查看子任务分工、消息、改动和合并结果。 | 在比较方案中为两个已提交页面分别采集截图。 |
| 5 至 8 分钟 | 确认 Mac 成果已归档，停止该执行端。在另一台设备要求 homelab 补充雨天安排。 | 核对 Mac 联系超时，homelab 的新提交时间晚于断线时间。 |
| 8 至 11 分钟 | 选定方案，打开互动预览。执行投票验收。 | 浏览器读取票数，实际点击，重新打开页面核对票数增加一票，并保存截图。 |
| 11 至 12 分钟 | 选择上一版本，查看代码、差异、截图和只读预览。 | 历史页面不能投票，当前分支的 HEAD 保持不变。 |

首次生成受模型响应时间影响。彩排中两份初稿从首次领取到都能比较超过 14 分钟。答辩前保留带时间和提交编号的真实初稿。现场启动另一组任务后，展示已完成初稿时明确说明来源。优先现场演示退回修改与真实投票。Mac 未提交的修改留在本机，继续执行的是 homelab 自己的任务。

## 成员与本机子任务

任务组内指定 `assignee_id` 的卡片由成员本人认领。认领后可以手动处理或选择自己的执行端。退回到本人的人工验收任务时，使用该执行端继续。创建者对整组设置的并发上限覆盖所有成员。

主 Agent 可以用 Codex 原生子 Agent 检查页面，也可以通过本机工具分配工作。每次执行使用独立的标准输入输出连接，消息只在同一父任务下寻址。浏览器显示实际发出的消息、工具摘要、改动文件、验证结果和回复。临时线程结束前采集事件。原始命令、终端输出和内部推理不写入轨迹。

| 工具 | 作用 |
| --- | --- |
| `cloudlet_delegate` | 指定名称、任务、写入范围和 `shared` 或 `worktree`。共享目录的声明范围重叠时等待，独立工作树从父提交创建。 |
| `cloudlet_send`、`cloudlet_inbox` | 给主 Agent 或同级子 Agent 发送和读取消息。 |
| `cloudlet_result` | 等待交付并返回结果、提交编号和差异。 |
| `cloudlet_review` | 主 Agent 审查后选择是否合并。执行端在临时工作树运行独立验收，核对执行权和两端的 HEAD 后更新父任务分支。 |
| `cloudlet_revise` | 在原执行端上从同一任务已记录的未合并子提交继续修改，再提交审查。 |

共享目录只供互相信任且网络策略一致的协作者使用。文件范围用于协调并发。不同授权范围使用独立仓库和沙箱。受信任的执行服务管理 Git 元数据和提交，冲突或目录内已有未提交修改时停止合并。自动合并仅限任务分支。

## 版本与浏览器权限

`--archive-dir` 只导出所选目录的已提交 UTF-8 文本和差异。归档最多 512 个文件，正文和差异合计最多 4 MiB。隐藏路径、链接和密钥文件不能归档。主分支验证和快照均按完整 Git 提交编号进行。对同一提交的重试保留执行记录。

在项目下使用 `tasks/{taskID}/workspace` 读取授权历史，写入需有效的执行编号和执行凭据。指定记录编号可读归档，追加 `/screenshot` 可读截图。向记录提交 `{"vote":false}` 只截图，提交 `{"vote":true}` 会实际投票。仅当前已验证的交付允许投票。截图和源码存放在站点存储目录的 `workspaces` 下。

页面保留 `id="vote"` 的按钮与 `id="count"` 的计数元素，使用内联样式和 SVG。工作台在隔离页面中提供点击事件。历史版本禁用脚本。验证使用临时专用页面、随机路径和独立浏览器会话。管理凭据不转发给页面。每个项目使用 `vote-项目UUID.localhost` 作为计票 Worker 域名。

## Linux 部署

使用 Docker、gVisor 的 `runsc`、Codex CLI 和已接入 Magpie 的本机账户。为每个受信任工作空间建立独立的 Docker 内部网络，名称为 `cloudlet-agent-空间名`，标签 `io.cloudlet.scope` 等于网络名称。用[执行端镜像定义](../runtimes/agent/Dockerfile)、[启动脚本](../runtimes/agent/start.sh)和本机 Linux 版的 `codex` 与 `codex-code-mode-host` 构建镜像。记录完整镜像 ID。

运行 `cloudlet model-bridge --socket /绝对路径/service.sock`。套接字目录权限为 0700。模型代理只接收本机已配置模型的 Responses 请求。使用[专用代理配置](../runtimes/agent/bridge.conf)启动非特权 Nginx，名称为 `cloudlet-空间名-model`。将套接字所在目录只读挂到 `/bridge`，只接入该内部网络。执行端增加 `--magpie --runsc-image "$IMAGE" --model-network "$NETWORK"`。每个容器限制为 2 核、1536 MiB 内存和 256 个进程。验收程序必须存在于镜像和执行机器上，验收容器禁用网络，目录只读。

浏览器预览使用另一个独立 Nginx 容器和套接字目录。代理只连接浏览器所在的 Docker 网桥，不发布宿主机端口。管理配置 `preview_socket` 指向这个目录中的 `service.sock`，`preview_origin` 填写 Chromium 可访问的私有 HTTP 地址和端口。代理进程与服务使用同一用户编号。更换容器地址后重新核对配置。保留既有管理 API 和 Gateway 的回环监听。

升级前核对运行中任务并备份 PostgreSQL、站点存储、Worker 产物、对象数据卷、实例密钥和构建快照。先在独立数据库恢复并迁移，验证登录、工作空间和预览。再切换正式实例，核对就绪状态和旧数据。升级验证失败时停止写入，恢复匹配的数据库、产物、配置和程序。
