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
