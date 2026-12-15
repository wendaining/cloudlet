# Worker 发布

首个无状态 Worker 通过共享管理 API 发布，项目所有者和 developer 成员可以调用。项目成员可以查询版本、执行、副本和 Operation。输入为已经打包的单文件 JavaScript ES Module，入口固定为 `index.mjs`，模块 UTF-8 字节上限为一 MiB。

## 运行配置

`make dev` 为每个实例生成产物目录、主机预算与项目初始配额。直接运行 Go 服务时，按 [本地开发与服务器部署](development.md) 配置管理数据库、实例、平台密钥和静态站点目录，并在 JSON 配置中声明 `workers`。

```json
{
  "workers": {
    "directory": "/srv/cloudlet/workers",
    "host_id": "local",
    "service_gateway_address": "host.docker.internal:8082",
    "host_budget": {
      "cpu_millis": 4000,
      "memory_bytes": 4294967296,
      "instances": 4
    },
    "project_quota": {
      "cpu_millis": 2000,
      "memory_bytes": 1073741824,
      "instances": 2
    }
  }
}
```

预算须包含至少 1000 CPU 毫核、256 MiB 内存与一个实例。项目首次发布时登记配置中的初始配额，已有配额保持原值。每个执行使用固定的 1000 CPU 毫核、256 MiB 内存、128 个进程和 1024 个文件句柄上限。部署机器需要让 Go 服务能够访问 Docker 发布的回环端点。

`service_gateway_address` 是 Worker 容器访问内网 Gateway 监听的正向地址，格式为 `host:port`，不能使用容器回环地址。服务在主机上监听对应端口，并用实例与平台密钥生成稳定的访问令牌。该地址会写入不可变部署配置，同一实例重启时应保持相同端口与地址。

初始化验证配置、目录、Docker Linux 引擎、固定镜像摘要与 PostgreSQL 控制锁。依赖失败时终止启动。控制连接失效时，取消正在执行的发布并拒绝新发布，已有容器继续运行。

## 管理 API

```text
POST /api/v1/projects/{projectID}/workers/{name}/deployments
Content-Type: application/json
Idempotency-Key: first-publication
```

```json
{
  "module": "export default { fetch() { return new Response('cloudlet') } };",
  "compatibility_date": "2026-10-12",
  "hostname": "worker.localhost"
}
```

Worker 名称由小写字母、数字和单个连字符分隔的名称段组成，最多 63 个字符。域名不包含端口。兼容日期使用固定 workerd 支持的日期，当前最晚为 2026-10-19。模块及配置按 SHA-256 保存为独立不可变产物。

可选的 `environment` 将名称与字符串映射到 Worker 的 `env` 文本绑定，例如 `{"APP_MODE":"staging"}`。每个版本的运行配置按摘要引用对应值，后续发布会创建新的配置快照。最多可声明 64 个名称，每个值最多 4096 个 UTF-8 字节，所有值合计最多 65536 个字节。值允许为空。普通文本绑定的值保存在项目运行产物中，凭据使用项目凭据管理。
可选的 `secrets` 将项目凭据版本绑定到 Worker 的 `env`，例如 `[{"name":"TOKEN","secret_version_id":"..."}]`。名称与 `environment` 共用命名规则和总数上限，且不能重名。服务在准备部署时按项目解密所选版本，跨项目或未知版本按不存在返回 404；凭据值只在部署时写入运行产物并注入 workerd，响应与查询只返回名称和版本标识。部署记录固定该版本引用，后续追加新版本不会改变已有部署；需要更新时用新版本发布候选版本并激活。凭据值受 Worker 文本绑定限制，每个最多 4096 个 UTF-8 字节，超过时返回 400。
可选的 `service_bindings` 将同项目 Worker 绑定到另一个 Worker 的 `env`，例如 `[{"name":"BACKEND","target_worker_id":"..."}]`。部署时只按当前项目解析目标，目标必须存在活动版本并具有运行中的执行，未知或跨项目目标返回 404，未活动或执行已停止的目标返回 409。绑定固定目标 Worker 标识，运行请求通过受令牌保护的内网 Gateway 指向目标当前活动路由，因此目标切换版本或恢复历史版本后调用方无需重新部署。目标处理请求的路径、查询、方法和请求体与调用一致。最多声明 64 个服务绑定，名称与环境变量、凭据和 Durable Object 绑定不重复。部署响应只返回名称、目标 Worker 标识与名称，不返回内网地址或访问令牌。
可选的 `compatibility_flags` 接受最多 64 个显式标志，例如 `["nodejs_compat"]`。兼容日期与声明标志一起交给固定 workerd 验证，未知或与日期冲突的标志会使预检失败。通过验证的标志固定在运行配置与版本记录中，发布响应和版本查询均返回该列表。

发布先预留容量，再预检模块并启动实际 workerd。真实回环端点的 GET `/` 返回 200 至 399 后，在同一事务中登记活动版本、执行标识和域名路由。项目内其他路由保持有效。Gateway 应用已提交快照后返回 201，响应包含 `id`、`worker_id`、`execution_id`、`operation_id`、产物摘要、容器标识和操作终态。响应同时包含 `desired_replicas` 与 `replicas`，其中 `replicas` 列出该部署的执行记录及 `pending`、`running`、`draining` 或 `stopped` 状态。`Location` 指向版本查询地址。

同一 Worker 的相同幂等键与请求返回同一结果，已结束操作的重试返回 200，并保留成功或失败终态。更换请求内容时返回 409。存在未完成发布时，新的发布请求返回 409。已提交活动版本后的快照同步或收尾失败，可以通过重复原请求完成。显式切换已有活动版本由 #35 交付。

请求格式无效返回 400，未登录返回 401，查看者发布返回 403，非项目成员、凭据版本或 Worker 服务目标不属于该项目返回 404。域名冲突或 Worker 服务目标不可用返回 409。凭据解密密钥不可用时返回 503。模块预检或就绪失败返回 422，容量不足返回 429。已有版本记录的发布响应通过 `Location` 提供查询地址，包括激活时发生冲突和发布尚未完成的 409 响应。版本尚未登记时省略该响应头。失败版本保留原因与 Operation。确定失败时先确认容器删除，再释放容量。执行结果不明时保留容量与执行记录。

控制器启动时按本实例的容量预留核对未完成部署。候选容器通过归属、镜像、资源上限、项目网桥和真实 HTTP 就绪检查后，已有活动版本的部署恢复为 `ready` 并结束原发布 Operation，首版部署继续完成激活。候选缺失、配置不一致、项目网桥不符或就绪失败时，控制器先确认容器删除和容量释放，再把部署与 Operation 记录为失败，原活动版本和路由保持不变。已提交的激活会继续完成路由同步、旧执行排空和停止。尚未提交的激活会在候选核对通过后重试切换。

```text
GET /api/v1/projects/{projectID}/worker-deployments/{deploymentID}
```

查询返回不可变版本、最近执行、副本列表与操作结果。Go 客户端使用 `pkg/client.PublishWorker` 和 `GetWorkerDeployment` 调用相同接口。

```text
GET /api/v1/projects/{projectID}/workers/{name}/deployments?limit=50&cursor=...
```

按创建时间与版本标识倒序分页列出该 Worker 的不可变版本，并返回 `active_deployment_id` 标识当前活动版本；尚无活动版本时省略该字段。`limit` 取 1 至 100，默认 50。首次查询省略 `cursor`，后续请求使用上一页返回的 `next_cursor`；伪造、超长或格式无效的游标返回 400。项目所有成员（包括查看者）均可读取；非项目成员与未知 Worker 返回 404。响应不包含凭据明文。

### 从历史版本恢复

```text
POST /api/v1/projects/{projectID}/worker-deployments/{deploymentID}/restore
Idempotency-Key: restore-version-a
```

项目所有者和开发者可以恢复处于 `retired` 状态的无状态 Worker 版本。服务先校验模块、配置、部署清单、环境变量值和项目凭据版本，再重新生成 workerd 配置并与历史配置摘要核对。校验通过后，服务创建新的不可变版本，复用容量预留、真实预检、workerd 启动、HTTP 就绪检查和域名切换流程。路由切换提交后，Gateway 应用新快照，服务等待旧版本在途请求完成，再停止旧执行并释放容量。

响应返回新版本详情，`Location` 指向该版本。新版本保存历史版本的产物摘要、配置摘要和绑定，活动版本指向新版本。首次成功返回 201，相同幂等键重试返回 200 和原结果。更换来源版本复用同一幂等键返回 409，来源版本不是 `retired` 状态或存在未完成发布返回 409。历史产物或绑定缺失返回 422，容量不足返回 429，凭据解密密钥不可用返回 503。查看者返回 403，非项目成员返回 404。Go 客户端使用 `pkg/client.RestoreWorkerDeployment` 调用该接口。

升级前登记的版本没有部署清单。此类版本仅在服务能用模块、兼容配置和已记录凭据重新生成完全相同的配置摘要时才能恢复。版本包含环境变量或 Durable Object 绑定而无法核对时返回 422。当前接口只恢复无状态 Worker，Worker 存在 Durable Object 绑定或存储时返回 422。

### 多副本扩缩容

活动中的无状态 Worker 可以通过显式副本数扩缩容。项目所有者和开发者可以调用接口，查看者返回 403，非项目成员或未知 Worker 返回 404。

```text
POST /api/v1/projects/{projectID}/workers/{name}/scale
Content-Type: application/json
Idempotency-Key: two-replicas
```

```json
{
  "replicas": 2
}
```

`replicas` 取 1 至 64。没有活动版本或 Worker 声明了 Durable Object 时，超过一个副本的请求返回 409。容量不足返回 429，新副本在就绪检查期限内没有通过时返回 422。前一种情况不创建新容器，后一种情况先停止并删除新容器、释放容量，再保留原活动副本和路由。

扩容先为所有新增副本创建待启动执行并预留项目与主机容量。每个新副本通过真实 workerd 的 HTTP 就绪检查后，服务才在一个事务中提交期望副本数并替换域名路由的全部上游目标。任一新增副本失败时，全部新增执行都得到清理，原活动版本保持服务。Gateway 对同一活动版本的就绪副本按顺序轮流转发请求。

缩容先在路由快照中移除多余上游目标并应用到 Gateway，使新请求只进入保留副本。服务随后最多等待 15 秒处理已选中被移除目标的请求，再停止并删除对应容器，确认清理后释放容量并记录新的期望副本数。重复请求使用原幂等键，已完成或已失败的操作返回原终态。`pkg/client.ScaleWorker` 调用相同接口，MCP 客户端使用 `scale_worker` 工具。

### MCP 发布

客户端使用当前管理会话 Cookie 连接 `/mcp`。先调用 `get_project` 确认项目可访问，再用 `publish_worker` 提交 `project_id`、`name`、`idempotency_key`、`module`、`compatibility_date` 和 `hostname`。管理 API 核查项目所有者或开发者权限。可用结果包含 `worker_id`、`deployment_id`、`operation_id` 与 `operation_outcome`，随后可用 `get_operation` 和同一项目标识查询终态。已记录版本的发布失败也会返回操作标识。重试同一发布时复用原幂等键和参数。`scale_worker` 使用相同的项目权限和会话校验，提交 `project_id`、`name`、`idempotency_key` 与 `replicas`。

读取活动版本时，管理 API 通过 Docker 核对原执行容器。容器退出后，`execution_state` 为 `stopped`，`last_exit` 记录原因、观察时间以及 Docker 提供的结束时间和退出码。容器重新运行后，执行状态更新为 `running`，最近退出记录仍可查询。发布 Operation 保留原终态。

### Durable Object 存储

首次发布可声明 SQLite Durable Object 类与绑定。持久卷只授予一个执行写入权限，原容器重启后继续使用原卷。带持久状态的版本升级由 #51 交付，交接时须确认原执行停止后才授予新执行写入权限。

```text
GET /api/v1/projects/{projectID}/workers/{name}/durable-object-namespaces
```

返回该 Worker 的 Durable Object 命名空间、当前执行所有者与迁移状态。命名空间标识由项目、Worker 名与类名稳定推导，跨代码版本保持不变。`migration_status` 取值：`unowned` 表示没有执行持有存储，`migrating` 表示候选执行已声明所有权但尚未成为活动版本，`active` 表示活动版本持有存储，`stale` 表示所有者执行已停止或其版本不再服务。未绑定 Durable Object 的 Worker 返回空数组；非项目成员与未知 Worker 返回 404。

在交接变更存储所有者之前，发布流程会核对新声明与既有命名空间：每个已登记的命名空间都必须以相同的稳定标识和类名继续声明，新增类允许，删除或改名的类会以 422 拒绝并说明具体类名。拒绝发生在所有者变更之前，原活动版本继续服务，原有 Durable Object 数据仍可读取。

## 验收

运行 `make dev`，使用项目所有者或 developer 会话发送上述发布请求。然后通过 Gateway 访问所声明的域名，核对 Worker 正文。读取 `Location`，比较上传模块的 SHA-256 与 `artifact_digest`，并用 Docker inspect 核对容器标识、归属标签和资源限制。用另一项目会话查询同一版本，确认返回 404。

自动验证命令与覆盖范围见 [测试说明](testing.md)。PR 审查者亲自执行发布、公开访问与元数据核对，并记录环境、实际操作和结果后批准。

## 停止指定部署

所有者或开发者可以使用管理 API 的 `POST /api/v1/projects/{projectID}/worker-deployments/{deploymentID}/stop`，或调用 MCP 工具 stop_worker_deployment。命令行先查看活动部署编号，选择要停止的版本。以下命令使用已登录的 CLOUDLET_COOKIE。

```sh
cloudlet workers list --project "$PROJECT"
cloudlet workers get "$DEPLOYMENT_ID" --project "$PROJECT"
cloudlet workers stop "$DEPLOYMENT_ID" --project "$PROJECT"
```

停止操作只针对给定的部署编号。相同请求返回原来的 worker.stop 操作。重新发布后再次提交旧的停止请求，新版本继续提供服务。非成员和未知版本返回 404，查看者返回 403。

停止候选版本保留当前活动路由。停止活动版本前，先处理仍在准备或已经就绪的候选版本，并解除其他活动或候选 Worker 对该服务的依赖。版本不符、依赖未解除或操作尚未完成时返回 409。

停止活动版本时，在同一事务中撤回该版本的根路由、清除活动部署标识并记录待清理目标。Gateway 停止向该版本转发新请求，每个上游最多等待 15 秒让现有请求结束。控制器核实各个执行的容器归属并删除容器，确认释放容量后结束本次操作。中途重启时，控制器先继续完成已经登记的停止操作。

停止后版本状态为 retired。版本记录、构建产物、Durable Object 命名空间与持久卷保留。再次使用同名 Worker 和新操作键发布时复用原资源标识。

## 在工作台核对 Worker

打开项目工具中的运行资源，选择 Worker。展开服务可以核对当前版本、服务地址、最近操作和各次执行。部署历史列出每个版本的运行环境、入口、产物与配置摘要。活动版本旁的服务链接指向 Gateway。

容器控制器核查未登记的执行时，同时查询 Worker、应用容器和浏览器会话的资源归属。Worker 控制器重启时会核对已有容量预留、网络和运行归属。仅在缺少根路由且原部署仍然活动、各副本都通过就绪检查时，重新登记该路由。已停止的版本不会重新激活。
