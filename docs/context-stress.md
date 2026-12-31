# 执行端上下文与 GC 压测

[执行端](agent-runner.md#中断与验收)每轮从任务详情构造一次模型输入。压测分别检查交接信息是否完整，以及 Go 构造输入时的耗时、分配量和垃圾回收次数。任务历史始终保存在工作台。

## 回放同一批轨迹

在仓库根目录运行以下命令。常规 Go 测试也会回放[压缩语料](../internal/agent/testdata/context.jsonl.gz)，逐轮检查普通任务与评测任务的输入。回放只需要本地文件和 Go 依赖。

```sh
go test -race -count=1 -run '^TestRecordedContext$' ./internal/agent
```

比较两个版本时，选用本地已有的可信基线提交。以下命令以 `8dd80ed` 为基线，用当前工作区的代码比较三次。

```sh
mkdir -p .local
out=$(mktemp -d "$PWD/.local/context.XXXXXX")
for run in 1 2 3
do
  node scripts/compare-context.mjs 8dd80ed internal/agent/testdata/context.jsonl.gz "$out/$run.json" || exit 1
done
```

[对比脚本](../scripts/compare-context.mjs)在临时 Git 工作树中检出基线，通过 Go 的 `-overlay` 选项给两个版本使用同一份[回放代码](../internal/agent/context_replay_test.go)。它复制一次输入文件，记录 SHA-256、版本、工作区状态和 Go 版本。报告中的 `before` 为基线，`after` 为当前工作区，`delta` 为后者减去前者。请使用新文件保存每次报告。

脚本检查语料顺序、工具事件与任务活动的对应关系、会话连续性和样本完整性。当前版本只要有一轮内容检查失败，脚本就会以非零状态退出。耗时和 GC 次数受机器负载影响，单独列在报告中。

## 用管理 API 生成新语料

准备好[本地开发环境](development.md)后，在完整的 Git 检出目录运行。测试通过 Testcontainers 启动独立 PostgreSQL，执行迁移，使用管理服务、项目成员会话和实际 Git 命令。测试只读本仓库的构建文件版本。

```sh
mkdir -p .local
out=$(mktemp -d "$PWD/.local/context.XXXXXX")
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
CLOUDLET_CORPUS="$out/turns.jsonl" CLOUDLET_SESSIONS=4 CLOUDLET_TURNS=96 \
  go test -race -count=1 -timeout=25m -tags=integration -run '^TestContextCorpus$' ./internal/controlplane
node scripts/compare-context.mjs 8dd80ed "$out/turns.jsonl" "$out/report.json"
```

[生成器](../internal/controlplane/context_corpus_integration_test.go)要求输出路径为绝对路径，文件必须尚未创建。每种场景默认生成 1 个会话，每个会话默认 32 轮，最少 2 轮。这里的一轮指一次任务快照。压测直接登记活动和检查点，可以跨越一次 `agent watch` 的轮数上限。每次新建任务都会产生新的标识和时间戳。需要精确复测时请保留原文件。

每行 JSON 对应[类图](../models/class-agent-context.mmd)中的一个会话轮次。每个场景有独立的任务、答复、知识引用和执行记录。

| 字段 | 用途 |
| --- | --- |
| `scenario`、`session`、`turn` | 标识场景和从 1 开始的会话、轮次编号 |
| `sessions`、`turns` | 每种场景的会话数与每次会话的总轮数 |
| `tools` | 本轮每次 Git 调用的参数、退出码、标准输出摘要和管理 API 返回的活动编号 |
| `detail` | 本轮结束时读取的任务详情，含最近 50 条活动和单独保存的最新检查点 |
| `expect` | 要保留的检查点、下一步、答复、知识正文和版本，以及应排除的内容 |

每轮执行 `git rev-parse` 和 `git version`，工作台接收公开摘要。语料只包含隔离测试项目中的数据。回放读取已登记的结果，文件内的命令参数只用于核对记录。

| 场景 | 负载与检查内容 |
| --- | --- |
| long | 每轮提出一个构建文件问题，检查点记录查询摘要。检查最近 20 条可用活动的内容、顺序和最新检查点的唯一性 |
| tools | 每次会话的最后一轮连续上报 51 个工具事件。检查点已在活动页之外，交接时仍需保留。工具事件不进入模型输入 |
| conflict | 同一问题先得到答复，随后另一份请求被撤回。知识库发布与引用版本冲突的新版。核对已确认答复和原版知识，排除撤回原因和新版正文 |
| pressure | 每次会话的最后一轮提交四份各 45000 个汉字的活动详情。检查最近三份完整保留，并保留检查点、下一步、答复和引用知识 |

各轮都另行检查评测模式。评测输入保留执行检查点，排除项目知识、决策、评论和普通产物。边界测试还覆盖 JSON 转义、刚好达到 512 KiB、超出一个字节、必需内容超限和缓冲区释放。

## 实测结果

在 Apple M4 Pro、macOS arm64、Go 1.27.5 上，对 `8dd80ed` 和 `1bf0a15` 运行上述对比。压缩语料 SHA-256 为 `805fd28e66dad44b27a8f94ac9c3041d5bfa84620584139546a314c2bfe656cf`。

16 个会话共 1536 轮，实际调用 Git 3268 次。普通任务的内容检查通过数从 1148 轮提高到 1536 轮，评测隔离检查在两个版本均通过 1536 轮。当前版本最大的 JSON 正文为 405765 字节。

| 场景 | 基线通过轮数 | 当前通过轮数 | 基线每轮耗时（纳秒） | 当前每轮耗时（纳秒） | 基线每轮分配（字节） | 当前每轮分配（字节） |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| long | 384 | 384 | 7020 | 5814 | 15174 | 8107 |
| tools | 384 | 384 | 4269 | 3799 | 8328 | 6103 |
| conflict | 0 | 384 | 4723 | 3751 | 9127 | 6145 |
| pressure | 380 | 384 | 10300 | 7301 | 29068 | 11466 |

每次对比中，每个版本对全部普通任务快照重复构造 64 次提示，共 98304 次。计时包括基线拒绝的 4 轮超限输入，排除文件解压、数据库、工具执行、内容检查和模型调用。每组的均值包含该组全部轮次。表格取三次对比的中位数。

按每次对比的全部轮次计算，再取三次中位数。每轮平均耗时从 6.60 微秒降至 5.18 微秒，平均分配量从 15424 字节降至 7955 字节，计时期间 Go GC 总次数从 177 次降至 94 次。报告中的 `Rejected` 统计提示构造报错的轮数，`Failures` 按原因统计内容检查和构造错误。

这些数据衡量执行端提供的输入和构造成本。模型能否按确认过的文件名交付，另由[真实 Codex 测试](testing.md#本地-codex-执行端)验证。
