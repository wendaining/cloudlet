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

## 派发工作

```sh
bin/cloudlet agent queue "$TASK" --project "$PROJECT" --name codex --expected-version "$VERSION"
bin/cloudlet agent list "$TASK" --project "$PROJECT"
bin/cloudlet tasks get "$TASK" --project "$PROJECT" --output json
```

这些命令使用 CLOUDLET_COOKIE，也可分别指定 email。分派前通过任务详情核对负责人、要求、下一步和最新版本号。任务依赖、评审和验收约束见[任务协作](workboard.md)。同一目录只允许一个执行端持有工作锁。

## 中断与验收

执行端每 10 秒续约。按 Ctrl+C 终止本地进程后，服务等到执行权到期，再按剩余恢复次数重新排队。重新启动同名执行端即可接手。使用同一工作目录才会保留尚未提交的文件更改。要停止任务且取消自动恢复，使用以下命令。

```sh
bin/cloudlet agent cancel "$RUN" '暂停验收' --project "$PROJECT"
```

Codex 可以提交检查点、请求决策、报告受阻或申请验收。下一轮读取任务描述、当前步骤、最近活动、检查项和已记录的答复。决策优先交给评审人，未设置时交给任务创建者。

执行端记录公开的工具类型、退出码、用量和结果摘要。原始命令行、工具原文和内部推理不会自动写入任务活动。模型提交的摘要和详情对项目成员可见，应避免在任务中放入凭据。

执行端将本地验收程序的退出码、程序名和完整输出的 SHA-256 摘要写入执行记录。验收失败时，它可以将前 8192 字节输出提供给下一轮 Codex 修复。验收程序应避免输出敏感内容。默认每次领取最多执行三轮，总时限为 30 分钟。通过 turns 和 timeout 参数调整限制。指定 once 时只检查一次队列。

## 自动发布单页预览

可以在本机指定交付目录、独立的预览站点和预期正文。例如，核对指定版本号是否出现在新页面中。执行端要求项目所有者权限。此操作在 Gateway 的站点根路径公开指定页面，使用专用站点名称。

```sh
bin/cloudlet agent watch --project "$PROJECT" --name codex \
  --email "$EMAIL" --workspace "$CHECKOUT" --sandbox workspace-write \
  --preview-dir public --preview-site revision --preview-contains "$REVISION" \
  -- grep -qF "$REVISION" public/index.html
```

这里发布 public/index.html，域名为 revision.localhost。以执行端为单位配置一个专用目录和站点。启动前确认目录仅用于交付，首页不含敏感内容。上传的归档会关联到来源任务，作为验收依据保留。执行端只打包这一个 UTF-8 文件，最大 2 MiB，拒绝隐藏目录、越界路径、符号链接和硬链接。页面需要的样式、脚本和图片应内嵌在文件中。预览响应使用限制外部资源和表单的内容安全策略。

执行端在工作开始前读取当前发布修订值，验收程序通过后核对上传摘要。首次发布绑定域名，后续激活要求当前修订值仍然匹配。站点已使用其他主域名时停止执行。发布后，执行端通过[站点验收](workboard.md#站点验收与重验)核实已发布版本、归档摘要、预期正文和实际首页摘要。失联后重试可能产生新的历史版本，已经发布的页面保留供审查。

## 运行对照评测

项目所有者先在来源任务的验收页签[建立一组对照](workboard.md#从纠正记录建立对照评测)。在安装有 Git 和已登录 Codex 的本机，使用创建评测的账号运行页面提供的命令。

```sh
bin/cloudlet agent evaluate "$CASE_ID" --project "$PROJECT" \
  --endpoint "$ENDPOINT" --email "$EMAIL"
```

执行端从管理 API 下载指定版本，核对 ZIP 和首页各自的 SHA-256。每组都在独立的临时 Git 目录中从同一份 public/index.html 开始。Codex 使用 workspace-write，每组最多三轮，共用十五分钟。两组都使用本机 Codex 的默认模型。该命令比较的是提示词变更。需要跨时间比较时，另行记录本机 Codex 版本和实际模型配置。

本地用 cat 读取输出，计算首页的摘要。执行端把输出作为独立站点版本上传，不激活发布。管理服务从存储中重新打开该版本并判定结果。正常退出后删除临时目录。终端的标准输出提供整组 JSON，执行过程写入标准错误。

执行中止后重新运行同一命令可以继续尚未开始的一组。执行端失联时先等本次执行权到期。需要额外人工输入、被取消、执行失败或失联的组保留执行原因，没有得分。要从头比较，回到来源任务选择按相同条件重跑。
