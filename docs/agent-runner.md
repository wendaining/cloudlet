# 从本地执行项目任务

Cloudlet 保存工作进度，本地 Codex 在负责人选定的 Git 目录中工作。执行端只领取当前账号在指定项目中分派给此名称的任务。管理服务不接收模型密钥、工作目录或启动命令。网页关掉后，只要执行端、管理服务和登录会话可用，后续任务就可以继续。

## 启动

准备受信任的 Git 工作目录、登录过的 Codex CLI 和独立验收程序。先运行 `codex login status`。在项目根目录执行 `make build`，使用本地终端启动执行端。示例针对已包含 Go 测试的工作目录。

```sh
bin/cloudlet agent watch --project "$PROJECT" --name codex \
  --email "$EMAIL" --workspace "$CHECKOUT" -- go test ./...
```

终端提示输入 Cloudlet 密码，会话只保存在本次进程中。已有 CLOUDLET_COOKIE 时可省略 email。远程地址必须使用 HTTPS，本地开发可以通过回环地址连接。会话最长有效期为 24 小时。会话到期后重新登录并启动执行端。

默认以 read-only 执行 Codex。确需修改文件时，由操作人在本机添加 `--sandbox workspace-write`。验收程序由本地账号执行，可能运行项目代码。只在自己信任的工作目录中使用，提前核实验收程序及其输入。单独的项目工作目录能避免其他任务改变验收对象。

## 本机子 Agent

使用 `--team` 通过 Codex App Server 的标准输入输出启动本机协作。此选项需要 `--plan`、`--worktrees` 和明确的 `--archive-dir`。在信任的工作空间内，主 Agent 可以分配共享目录或独立工作树，由执行端核对父任务和审查的提交。提交内容、用户授权、容器和验收方法见[协作与验收](agent-collaboration.md)。

执行端通过 Cloudflare Access 访问公网实例时，先执行 `cf access login "$ENDPOINT"`，再给 `cloudlet agent watch` 添加 `--cloudflare-access`。客户端通过 `cf access token` 读取应用凭据，只附加到指定的 HTTPS 来源。Cloudlet 账号仍需单独登录。会话到期后，重新登录并启动原执行端。

使用本机 Magpie 的执行端增加 `--magpie`。执行端检查本机 Codex 的模型配置和 Magpie 健康状态。模型凭据留在执行机器上。启用 `--runsc-image` 时，容器只能通过专用网络请求配置的模型。

## 并行执行任务组

要在网页上连续分派多组任务，可以先启动常驻执行端，再用同一账号在工作台选择执行端名称。下面的命令为当前项目中已有和以后新建的任务组提供两个进程，只领取分派给本账号和此执行端的组内任务。各组有独立的基础提交和并发上限。

```sh
bin/cloudlet agent watch --endpoint "$ENDPOINT" --project "$PROJECT" \
  --email "$EMAIL" --name codex --all-plans --parallel 2 \
  --workspace "$CHECKOUT" --worktrees "$WORKTREES" -- go test ./...
```

在有 Git 提交身份的本地仓库启动工作进程。将 PLAN 设为任务组编号，名称须在该组的执行端列表中。以下命令让同名执行端同时处理最多四项任务。服务还会检查整组的并发上限。

```sh
bin/cloudlet agent watch --project "$PROJECT" --name codex --plan "$PLAN" \
  --email "$EMAIL" --workspace "$CHECKOUT" --worktrees "$WORKTREES" \
  --parallel 4 --sandbox workspace-write -- go test ./...
```

CHECKOUT 是可信仓库的根目录，WORKTREES 是仓库外的独立目录。两者都使用绝对路径。指定 `--plan` 时，执行端在启动时把当前 HEAD 记录到本地 refs/cloudlet/plans/任务组编号/base。指定 `--all-plans` 时，每组首次创建工作树时记录 HEAD。后续执行端使用同一仓库、工作树目录和任务组编号即可接手。每项任务的目录名是任务 UUID，分支是 cloudlet/任务 UUID。执行端独占这项任务的工作目录，保留修改供重试和验收。

启用工作树并授予 workspace-write 后，执行端在本地验收前使用 git add --all 暂存任务目录内的修改。验收通过后，执行端核对索引和工作文件，将更改提交到本地任务分支。验收命令可以通过 CLOUDLET_TASK_KEY 读取该任务的 key。分派前请确认项目忽略规则和验收命令。只读模式适用于检查已有提交。

下游执行端先核对直接前置任务的本地分支和已验收的提交编号，再按任务编号合并。需要传递文件的执行端应共用同一本地仓库。分支缺失、版本不符或合并冲突会使该项任务失败，具体 Git 错误显示在本地终端。解决冲突并提交后，重新分派该任务。只有完成的前置任务才能提供提交，等待人工验收的结果继续保留在任务分支。

`--parallel` 支持 1 至 32 个进程。并发数大于 1 时需要 `--worktrees`。指定 `--once` 时，每个进程只领取一次。各项任务独立执行，所有进程结束后，只要有一项失败，命令就以非零状态退出。常驻进程在任务组停止后继续轮询，恢复时领取新一轮执行。

要发布组内某项任务的页面，使用 `--plan "$PLAN" --preview-task publish` 并提供下文的[单页预览参数](#自动发布单页预览)。将 publish 换成任务标识，给这项任务指定专门的执行端名称。在工作树模式下，执行端会先核对首页和本地 Git 提交中的文件内容。只有指定的任务会发布。需要在发布前人工验收时，将验收设在前置任务上。

## 确认执行端已联系项目

在工作台打开连接执行端，或在另一个终端运行以下命令。只处理指定[任务组](workboard.md#批量分派任务)时，在 watch 的验收命令前添加 `--plan "$PLAN"`。

```sh
bin/cloudlet agent status --project "$PROJECT" --email "$EMAIL"
```

每次请求领取任务或续约成功都会更新时间。联系记录按账号、项目和执行端名称区分。排队数量包含等待依赖、答复或计划时间的任务。执行中只统计执行权仍有效的任务。最近联系仅表示 45 秒内收到过请求。关闭进程后，记录会先显示超时，24 小时后清除。仍有任务排队时保留队列名称。

## 派发工作

```sh
bin/cloudlet agent queue "$TASK" --project "$PROJECT" --name codex --expected-version "$VERSION"
bin/cloudlet agent list "$TASK" --project "$PROJECT"
bin/cloudlet agent list --project "$PROJECT" --active --requested-by "$USER_ID"
bin/cloudlet tasks get "$TASK" --project "$PROJECT" --output json
```

这些命令使用 CLOUDLET_COOKIE，也可分别指定 email。USER_ID 是分派人的账号 UUID。省略 requested-by 可查询全项目的记录。使用 limit 指定每页 1 至 100 项，下一页用 before 传入上页的 next_before。

分派前通过任务详情核对负责人、要求、下一步和最新版本号。任务依赖、评审和验收约束见[任务协作](workboard.md)。同一目录只允许一个执行端持有工作锁。

## 中断与验收

执行端每 10 秒续约。按 Ctrl+C 终止本地进程后，服务等到执行权到期，再按剩余恢复次数重新排队。重新启动同名执行端即可接手。使用同一工作目录才会保留尚未提交的文件更改。要停止任务且取消自动恢复，使用以下命令。

```sh
bin/cloudlet agent cancel "$RUN" '暂停验收' --project "$PROJECT"
```

Codex 可以提交检查点、请求决策、报告受阻或申请验收。下一轮读取任务描述、当前步骤、最近活动、检查项和已记录的答复。最新检查点单独保留，大量工具日志不会把它挤出接手信息。决策优先交给评审人，未设置时交给任务创建者。

执行端为每轮任务的 JSON 正文保留 512 KiB。普通任务优先保留当前要求、下一步、检查项、待处理和已答复的请求、任务组说明、已完成的前置结果、引用知识、最新执行检查点和本地验收反馈。撤回的请求留在工作台。必需内容本身超限时，执行端停止本轮并报告错误。

执行端从任务详情的最近 50 条活动中按编号降序选取最多 20 条，跳过工具事件和已单独保留的检查点。剩余预算不足时，执行端移除最旧的整条活动，直到编码后的正文符合预算。工作台仍可分页查看原记录。复测方法见[上下文与 GC 压测](context-stress.md)。

普通任务的执行端会把每项已完成的直接前置任务的编号、标题和完成结果交给 Codex。需要下游使用的构建编号、文件名或决定应写入完成结果。任务详情的 dependencies 数组通过 blocker_outcome 提供该结果。

普通任务可以[引用知识](workboard.md#引用知识)。执行端把选定版本的标题、正文和版本号作为参考材料交给 Codex。知识库中其他条目、引用人和来源任务编号不随引用发送。引用内容会进入模型输入，请先核对是否适合分享。两组对照评测都不读取知识。

分派前先核对检查项。领取时还有未确认的项目，执行端会在原任务上登记失败，保留已有勾选，不调用模型或发布预览。处理好检查项后可以重新分派。已经领取的任务需要先取消本轮执行，才可手动变更检查项和验收条件。

常驻执行端遇到单项验收未通过、模型明确报告失败、检查项未完成或任务超时，在服务确认已登记失败后继续领取其他工作。`--once` 遇到这些情况会以非零状态退出。登录失败、执行权失效、服务不可用或无法确认写入时，执行端停止并输出错误。

启用预览后，本地验收程序通过仍需核对首页。首页缺失、为空、超过 2 MiB、编码无效或缺少要求的正文时，执行端会登记具体原因，跳过上传，按单项失败处理。工作目录不可用、检测到文件链接、读取出错或发布服务异常时，执行端停止。

执行端记录公开的工具类型、退出码、用量和结果摘要。原始命令行、工具原文和内部推理不会自动写入任务活动。模型提交的摘要和详情对项目成员可见，应避免在任务中放入凭据。

执行端将本地验收程序的退出码、程序名和完整输出的 SHA-256 摘要写入执行记录。验收失败时，它可以将前 8192 字节输出提供给下一轮 Codex 修复。验收程序应避免输出敏感内容。默认每次领取最多执行三轮，总时限为 30 分钟。通过 turns 和 timeout 参数调整限制。指定 once 时只检查一次队列。

## 自动发布单页预览

可以在本机指定交付目录、独立的预览站点和预期正文。例如，核对指定版本号是否出现在新页面中。执行端要求项目所有者权限。此操作在 Gateway 的站点根路径公开指定页面，使用专用站点名称。

```sh
bin/cloudlet agent watch --project "$PROJECT" --name codex \
  --email "$EMAIL" --workspace "$CHECKOUT" --sandbox workspace-write \
  --preview-dir public --preview-site revision --preview-host review.localhost \
  --preview-contains "$REVISION" \
  -- grep -qF "$REVISION" public/index.html
```

这里把 public/index.html 发布到 revision 站点，使用 review.localhost。省略 `--preview-host` 时，域名默认为站点名称加 `.localhost`，本例为 revision.localhost。负责人可以指定一个 `NAME.localhost` 域名。NAME 由 1 至 63 个英文字母、数字或连字符组成，首尾必须是字母或数字。请勿填写协议、端口或路径。实际访问端口由 Gateway 配置决定。

每个执行端使用独立目录和专用站点。启动前确认目录仅用于交付，首页不含敏感内容。上传的归档会关联到来源任务，作为验收依据保留。执行端只打包这一个 UTF-8 文件，最大 2 MiB，拒绝隐藏目录、越界路径、符号链接和硬链接。页面需要的样式、脚本和图片应内嵌在文件中。预览响应使用限制外部资源和表单的内容安全策略。

执行端在调用模型前检查已有的验收条件、站点域名和当前发布修订值。验收域名不符或站点还绑定了其他域名时，执行端停止。首次发布遇到域名占用会失败。后续切换版本时，服务会在同一事务中核对修订值和唯一域名。执行期间新增别名也会阻止切换，原版本继续提供服务。

验收程序通过后，执行端核对上传摘要。发布后，执行端通过[站点验收](workboard.md#站点验收与重验)核实域名、站点、已发布版本、归档摘要、预期正文和实际首页摘要。失联后重试可能产生新的历史版本，已经发布的页面保留供审查。

## 运行对照评测

项目所有者先在来源任务的验收页签[建立一组对照](workboard.md#从纠正记录建立对照评测)。在安装有 Git 和已登录 Codex 的本机，使用创建评测的账号运行页面提供的命令。

```sh
bin/cloudlet agent evaluate "$CASE_ID" --project "$PROJECT" \
  --endpoint "$ENDPOINT" --email "$EMAIL"
```

执行端从管理 API 下载指定版本，核对 ZIP 和首页各自的 SHA-256。每组都在独立的临时 Git 目录中从同一份 public/index.html 开始。Codex 使用 workspace-write，每组最多三轮，共用十五分钟。两组都使用本机 Codex 的默认模型。该命令比较的是提示词变更。需要跨时间比较时，另行记录本机 Codex 版本和实际模型配置。

本地用 cat 读取输出，计算首页的摘要。执行端把输出作为独立站点版本上传，不激活发布。管理服务从存储中重新打开该版本并判定结果。正常退出后删除临时目录。终端的标准输出提供整组 JSON，执行过程写入标准错误。

执行中止后重新运行同一命令可以继续尚未开始的一组。执行端失联时先等本次执行权到期。需要额外人工输入、被取消、执行失败或失联的组保留执行原因，没有得分。要从头比较，回到来源任务选择按相同条件重跑。
