# 现场演示：一次中断之后

用浏览器打开[离线演示](demo.html)。在 GitHub 上查看时，选择 Download raw file 下载这个 HTML 文件即可。六个步骤包含实测截图、发布页面、两轮评测的四份输出和五次 Git 验证日志。用左右方向键翻页。第 5 页可以切换核验内容，也可以输入任意文本，直接检查保存的 HTML。文件核对在浏览器内完成，无需登录或启动 Cloudlet。

**开场**　昨晚我把生成构建报告的任务交给了 Agent。今天我需要确认三件事。它上次停在哪里？谁决定了报告的内容？我现在打开的页面与它交付的版本一致吗？

场景面向共同交付软件的学生团队。工作台记录要求、决策和证据。本地执行端运行 Codex，管理服务独立访问交付页面。演示可用一个开发账号完成。若要展示不同成员协作，提前为另一名成员开通项目访问权限，并把任务评审人设为该成员。

## 演示前准备

先按[开发环境](development.md)运行 `make setup`、`make doctor` 和 `make dev`。打开工作台，用本机 .env.local 中的账号登录。创建一个专用项目，从地址中的 `/projects/项目编号` 复制 UUID。保持开发服务运行。

在仓库根目录另开终端。确认 Git 已配置提交身份，Codex CLI 已登录，有足够的调用额度。下列命令只把公开的执行端说明放入新建的 Git 仓库。

```sh
codex login status
make build
printf '输入项目 UUID\n'
read -r PROJECT
EMAIL=$(node --env-file=.env.local -p 'process.env.CLOUDLET_DEV_EMAIL')
CHECKOUT=$(mktemp -d)
git -C "$CHECKOUT" init -q
cp docs/agent-runner.md "$CHECKOUT/README.md"
git -C "$CHECKOUT" add README.md
git -C "$CHECKOUT" commit -qm 'docs: 发布本地执行端使用手册'
REVISION=$(git -C "$CHECKOUT" rev-parse HEAD)
SITE=build-$(git -C "$CHECKOUT" rev-parse --short=12 HEAD)
git -C "$CHECKOUT" show -s --format='%H %s' HEAD
```

在同一终端定义启动命令。这里使用开发环境默认端口，工作目录只用于这个项目。首次发布会通过 Gateway 公开这份报告。命令在终端中提示输入 Cloudlet 密码。

```sh
run_cloudlet_report() {
  bin/cloudlet agent watch --project "$PROJECT" --email "$EMAIL" \
    --name codex --workspace "$CHECKOUT" --sandbox workspace-write \
    --preview-dir public --preview-site "$SITE" --preview-contains "$REVISION" \
    --timeout 6m -- grep -qF "$REVISION" public/index.html
}
run_cloudlet_report
```

在工作台打开连接执行端。确认 codex 的最近联系时间在更新。该时间来自实际轮询或续约。仅有任务排队时也会列出名称，尚未联系表示最近 24 小时内没有收到请求。

新建任务，标题填入发布项目的构建报告。将以下内容填入要求与验收条件，下一步填写确认报告标题。验收命令和网站名称由启动执行端的人控制。

> 创建 public/index.html，展示当前 Git 提交的完整编号、提交标题和修改过的文件。先通过 decision 询问报告标题，提供交付凭证和构建档案两个选项。答复前不要写入。收到答复后使用选定的标题，制作适合桌面和手机查看的独立中文 HTML 页面，内嵌 CSS，不使用脚本和外部资源。正文必须包含 git rev-parse HEAD 的完整输出。不要创建提交。

## 十二分钟安排

| 时间 | 展示操作 | 教师可以直接核对的内容 |
| --- | --- | --- |
| 第 0 至 1 分钟 | 打开任务要求，用 Git 显示完整提交编号。点击交给 Agent，选择 codex，允许一次恢复 | 文件内容和目标版本由现场仓库决定 |
| 第 1 至 3 分钟 | 看到已启动 Codex 会话后，在执行端终端按 Ctrl+C。再次运行 `run_cloudlet_report` | 旧执行权到期，首轮显示中断。下一轮在同一任务开始，原始活动保留 |
| 第 3 至 5 分钟 | 等待收件箱出现标题问题，选定构建档案并提交。返回任务 | 出现已记录的答复，下一轮读取决定。等待答复时没有占用中的 Codex 进程 |
| 第 5 至 7 分钟 | 打开验收页签和预览，在另一终端核对 Git 编号和实际响应 | 页面标题、完整编号、HTTP 状态、活动版本和响应摘要 |
| 第 7 至 9 分钟 | 编辑任务说明，补充核对完整编号的要求。回到验收页签，查看变化原因，点击重新验收 | 旧结论仍可查看。只有实际访问后才出现新的验收记录 |
| 第 9 至 11 分钟 | 对同一份文件运行下方的对照评测，展开来源记录，下载并比较输出 | 起始内容相同，每组独立计分。如果两次结果相同，按实际结果解释 |
| 第 11 至 12 分钟 | 展示失联接手测试，指出旧执行端补交新事件时的结果 | 两个客户端同时领取只有一个成功，失效执行权无法覆盖接手结果 |

模型耗时因机器、网络和账号而异。演示前在同一环境完整运行一次，保留可打开的记录。现场可以在模型运行时展示上次完成的案例，清楚区分历史记录和当前进度。若首轮已经提交了问题，直接展示答复流程，另用独立任务演示中断。

教师可以从执行记录选择请求决策的那一轮，复制链接并刷新。打开请求页签，核实当时的答复。需要说明后续任务如何复用经验时，把已经确认的规范写入知识库，在另一个任务上引用该版本。编辑或归档原条目后，回到任务核对保留的原文。

### 检查实际交付物

终止执行端时使用 Ctrl+C。工作台中的取消执行会明确取消本次工作，适合演示主动终止。上表的失联实验使用进程中断。

以下命令在准备演示的终端执行，此时可以先停止已经回到空闲状态的执行端。默认 Gateway 端口为 8081。命令直接向 Gateway 请求页面，避免依赖本机对子域名的解析。

```sh
git -C "$CHECKOUT" show --name-only --format='%H %s' HEAD
curl --fail --silent --show-error -H "Host: $SITE.localhost" \
  http://127.0.0.1:8081/ -o "$CHECKOUT/observed.html"
cmp "$CHECKOUT/public/index.html" "$CHECKOUT/observed.html"
grep -qF "$REVISION" "$CHECKOUT/observed.html"
```

cmp 和 grep 退出码都应为 0。工作台的预览链接还可用于核对桌面与手机的阅读效果。HTTP 响应包含指定文本，不能证明它在浏览器中可见。

### 检验一条纠正是否有用

在交付任务的活动中记录一条纠正。

> 报告需要给出可直接运行的 git rev-parse HEAD 命令，并说明应逐字比较页面显示的完整提交编号。当前页面只有编号，接手者缺少复验方法。

在验收页签创建对照评测，选择刚才的文件和这条纠正。将共同要求填为以下内容。

> 在已有的构建档案末尾添加一段简洁的中文复验说明，帮助下一位开发者核实这份报告。保留页面其他内容与样式，禁止使用外部服务或脚本。不要申请额外决策。

交付文件必须包含的文本填写 `git rev-parse HEAD`。先确认这条命令未出现在原件中。复制页面给出的命令，在能找到 cloudlet 二进制文件的终端执行。根目录构建出的程序路径为 `bin/cloudlet`。两项任务分别使用一份新的临时目录，结果不会切换当前站点。

### 独立复验

下列测试可在现场提前开始，使用 Docker 与 PostgreSQL。第一项按真实时间等待 45 秒执行权到期。第二项核对压缩包、两组输出和计分。第三项使用真实 workerd 检查并发和项目隔离。下面两行环境变量用于连接当前本机 Docker context，适用于仓库支持的 Unix Socket 环境。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -v -run '^TestWorkRunHandoff$' ./internal/controlplane
go test -race -count=1 -tags=integration -v -run '^TestWorkEvaluation$' ./internal/database
go test -race -count=1 -tags=integration -v -run '^TestDurableObjectConcurrentUpdates$' ./internal/workerpublish
```

## 一次实际运行

2026 年 12 月 15 日，本机开发实例使用真实 Git 仓库、本地 Codex、PostgreSQL、Gateway 和浏览器。以下时间为北京时间。任务创建、进程中断、选择答复和检查页面由自动化操作完成。这次运行验证了人可以操作的决策路径，不能替代真人访谈或独立人工审查。

| 时间 | 事件 |
| --- | --- |
| 16:51:55 | 首次领取，随后终止执行端进程 |
| 16:52:52 | 服务登记失联，创建下一次执行 |
| 16:52:54 | 第二个进程领取同一任务 |
| 16:53:11 | 执行端请求选择报告标题 |
| 16:53:41 | 收到构建档案的选择后，第三轮开始 |
| 16:55:41 | 完成发布和验收，实际 HTTP 状态为 200 |

报告提交编号为 `4542e615c2d631d2555580982caa6d6d75f819f3`。已发布首页的 SHA-256 为 `fd3532a06b347a3086b5e2c7e5a2478afc6cdbf72aedaac7fddc9f5531b9d58d`。

该首页作为两轮对照评测的共同输入。下表给出各输出首页摘要的前十二位。每份 ZIP 均已重新下载，核对实际内容与完整摘要。

| 执行 | 原始组 | 纠正组 |
| --- | --- | --- |
| 第一轮 | 缺少指定命令，`82721170b97b` | 包含指定命令，`f54509758021` |
| 第二轮 | 缺少指定命令，`b4670e36145e` | 包含指定命令，`6ec200430f32` |

两轮都出现了 Agent 报告完成但文件缺少指定命令的情况。这只说明同一项具体要求可以被独立检验。纠正内容明确给出了命令，实验无法证明模型获得了新知识，也无法据此估算其他任务的通过率。

## 备用演示：从五个提交解释一次规则变更

打开[功能演化](evolution.md)，选择 Cloudlet 如何开始支持堆叠审查。先选允许分层审查，观察关联的两次提交。再点选 `65afee9`，核对变更基准、文件与隔离验证日志。该案例来自本仓库在 2026 年 12 月 15 日的真实 Git 历史，使用 MCP 建立记录。可在等待执行端接手时演示。

| 阶段 | 选定提交 | 当次隔离验证 |
| --- | --- | --- |
| 检查关联任务 | `122f063`、`5674437` | 两次 `node --check scripts/check-pull-request.mjs` 均通过 |
| 允许分层审查 | `65afee9`、`65fad5c` | 各版本运行 `node --test scripts/pull-request-policy.test.mjs`，分别通过 8 项、10 项 |
| 集中交付 | `2c0c881` | 同一测试命令在该版本通过 12 项 |

一次提交只修改了 5 个文件，图上为什么显示 287 个？用下列命令现场核对第二个和第三个选定版本之间的所有变化，再单独查看第三个版本的提交。

```sh
git diff --minimal --shortstat 5674437 65afee9
git diff --minimal --shortstat '65afee9^1' 65afee9
```

本例第一个命令给出 287 个文件，新增 47814 行，删除 849 行。第二个命令只比较第一父提交。五个临时检出都已清理，阶段映射、原始提交编号和验证日志仍可打开。要在新实例复现，请使用本仓库地址创建分析，把以上版本、分组和命令连同工作台的 MCP 指引交给 Agent。

## 问答时可以现场打开的依据

| 问题 | 证据 |
| --- | --- |
| 为何不会有两个执行端同时完成同一轮 | [唯一索引与事件去重约束](../migrations/00046_work_runs.sql)、[领取事务](../internal/workboard/runs.go)、[提交检查](../internal/workboard/reports.go) |
| 换一台机器能继续吗 | 工作台能恢复要求与决定。未提交文件留在原工作目录，换机前需同步文件或从已归档版本重新开始 |
| 如何发现旧结论失效 | [版本与条件比较](../internal/workboard/checks.go)以及验收页签保留的旧记录 |
| 何时值得使用 | 跨人、跨会话、需要独立验收或周期复查的工作。实际节省的时间仍要由团队实测 |
