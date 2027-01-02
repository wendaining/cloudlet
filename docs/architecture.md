# 架构

Cloudlet 把任务的要求、执行、决定与交付物保存在同一项目。浏览器、CLI 和 MCP 通过管理 API 读取这份记录。执行端在负责人选择的 Git 目录中工作，管理服务负责分派、恢复和复验。实际交付环境见[平台资源与部署设计](platform-design.md)和[执行环境设计](runtime-design.md)。

Cloudlet 在一台 Linux 服务器上管理计算资源。本地开发在成员电脑上运行 Go 与前端开发服务器，通过本机 Docker 启动 PostgreSQL 和执行环境。环境边界见 [本地开发与服务器部署](development.md)。

管理 API 和 Gateway 属于同一 Go 工程，分别监听独立端口。外部运行时由对应模块管理。

管理 API 采用 Gin，元数据通过 GORM 访问 PostgreSQL，管理界面采用 React 与 TypeScript。各项技术的职责、接口契约和工程约定见 [技术栈](technology-stack.md)。

## 核心约定

| 范围 | 约定 |
| --- | --- |
| 交接 | Task 保存负责人、当前要求和下一步。每次领取创建独立的执行凭据，Run 保留时限和结果 |
| 决策 | 阻塞请求进入接收人的收件箱。全部答复后重新检查依赖，符合条件才能接手 |
| 验收 | 本地程序验证工作目录。站点验收核对真实 Gateway 响应。对照评测读取归档中的实际文件 |
| 业务归属 | Project 管理成员、资源与配额，CLOUDLET_INSTANCE 标识开发或部署环境 |
| 资源身份 | Worker、Container 和命名空间使用稳定标识，Deployment 与 Execution 分别记录版本和实际执行 |
| 发布 | 代码和绑定形成不可变部署，验证就绪后激活，并更新内存路由快照 |
| 数据 | PostgreSQL 保存平台元数据，本地产物目录保存部署文件，workerd 持有 DO SQLite 状态 |
| 运行时 | workerd、用户容器和浏览器独立于 Go 进程运行，控制器按元数据重新接管 |
| DO 所有权 | 命名空间身份跨代码版本保持稳定，同一持久存储只授予一个执行所有者 |
| 能力声明 | 运行时版本与执行能力通过真实验证后登记，所有调用方使用同一管理 API |

应用服务负责权限、部署事务、操作记录和资源准入。执行模块负责真实运行时操作并返回观测结果。Gateway 读取已经提交的路由快照，执行公开请求转发。

## 模块边界

| 路径 | 职责 |
| --- | --- |
| cmd/server | 配置加载、信号处理和服务启动 |
| cmd/cloudlet | 基于共享客户端的命令行入口 |
| internal/config | 严格读取 JSON 配置并验证字段 |
| web/src/work | 项目任务、跨项目收件箱、执行轨迹、验收、目标与知识库，使用管理 API 和会话权限 |
| internal/controlplane | 管理 HTTP 接口 |
| internal/database | PostgreSQL 连接、迁移版本、账号与项目数据 |
| internal/workboard | 项目任务、执行队列、失联恢复、定期复查、资源归属与回收、站点验收、对照评测、活动、收件箱、决策、目标评审与知识库，接口见[任务协作](workboard.md) |
| internal/agent | 本地 Codex 进程、租约续期、运行记录、独立验收、单页交付与对照执行，见[本地执行端](agent-runner.md) |
| internal/siteartifact | 站点归档校验与提取。本地执行端和管理服务使用相同的单页读取规则 |
| internal/evolution | [功能演化](evolution.md)的 Git 镜像、独立检出、只读容器验证与阶段记录 |
| internal/operations | 操作记录的幂等登记、按项目查询与阶段推进 |
| internal/capacity | 主机与项目容量的事务预留、容器绑定、确认释放、占用查询与项目额度调整 |
| internal/executions | 容量准入后的容器启动、绑定校验、失败清理与确认释放 |
| internal/staticdeploy | 静态站点 ZIP 的保存、解包、不可变版本登记与首次发布 |
| internal/apigen | OpenAPI 生成的类型、Gin 接口和客户端 |
| migrations | 内嵌 SQL 迁移文件与当前版本 |
| internal/gateway | 按域名选择上游并转发 HTTP 请求，向同一路由的多个等价上游轮流转发并排空已移除的上游 |
| internal/routes | 持久化项目路由与有序上游目标并发布 Gateway 快照 |
| internal/server | 监听端口与服务生命周期 |
| internal/version | 构建版本和提交标识 |
| internal/workers | ES Module、Durable Objects 与同项目服务绑定的 workerd 配置、启动参数和镜像引用 |
| internal/workerpublish | 无状态 Worker 的产物、预检、容量准入、候选执行、路由切换与显式副本扩缩容 |
| internal/durableobjects | SQLite 命名空间、类绑定和存储挂载路径 |
| runtimes/workers | TypeScript Worker 构建命令与示例入口 |
| internal/containers | Docker Engine 镜像摘要准备、容器生命周期、项目隔离 bridge 网络与可写数据卷管理、受管理容器列举与按环境观测、回环端口或内部网络端点观测、HTTP 就绪探测、有字节与时间范围上限的日志读取与流式跟随、Docker 事件订阅与宿主配额支持报告 |
| internal/containerpublish | 容器创建、配置更新、停止、再次启动与删除，数据卷声明与持久化、容量准入、真实启动、HTTP 就绪、项目域名路由激活、取消尚未就绪的启动、容器日志查询与跟随日志流 |
| internal/browser | 复用容器管理的 Playwright 会话 |
| pkg/client | CLI 与其他客户端共享的 API 客户端 |
| internal/mcpserver | MCP 任务协作、分派、验收、资源管理与项目操作，复用管理 API 会话权限 |

PostgreSQL 保存账号、成员、任务、执行权、活动、决策、目标、知识、验收依据和资源归属。文件归档存放在实例的产物目录，数据库记录版本和内容摘要。任务通过资源标识引用已有执行环境。任务完成后，仍需作为验收依据的文件继续保留。

项目拥有稳定的 project_id。创建项目在事务内写入项目和创建者的 owner 成员记录。项目列表和单项目读取同时校验当前会话账号的项目成员关系。项目成员列表对所有成员开放；所有者可以按邮箱把已有账号添加为 developer 或 viewer，或更新已有成员的角色，创建者的 owner 身份保持不变。非成员访问返回 404，成员越权修改返回 403。

项目凭据按名称保存版本序列。所有者可以追加新版本并读取指定版本的值，项目成员可以查询名称与版本元数据。凭据值使用平台密钥通过 AES-256-GCM 加密后写入 PostgreSQL，关联数据绑定规范项目 UUID、凭据名称、凭据标识、版本标识和版本号。数据库记录平台密钥的 SHA-256 标识及每个版本使用的密钥标识，密钥不匹配时拒绝启动和写入。元数据接口和日志不返回明文。解密读取只在项目范围内执行，跨项目版本按不存在处理。凭据值按 UTF-8 编码限制为 1 至 65536 字节，请求体允许 JSON 转义所需的空间，不存在的凭据名称返回 404。Worker 部署可以在准备阶段按项目解密指定版本并作为 `env` 文本绑定注入，部署记录只保存名称与版本引用；跨项目或未知版本返回 404，后续轮换不影响既有部署。

## 当前接口

### 工作台

以下接口使用 `/api/v1/projects/{projectID}` 前缀。个人收件箱使用独立的 `GET /api/v1/inbox`。字段和错误响应见 [OpenAPI](../api/openapi.yaml)，操作条件见[任务协作](workboard.md)。

| 资源 | 职责 |
| --- | --- |
| tasks/{taskID}/workspace | 执行端用本次执行凭据提交版本归档与子任务记录。授权读者按提交查看源码、差异、截图和验收结果，见[协作与验收](agent-collaboration.md) |
| tasks、transitions、activity | 建立任务、变更状态、记录活动与跨任务分页追溯 |
| plans、plans/{planID} | 批量登记任务和前置关系，控制组内并发、暂停、停止与继续，读取各项任务和最近一次执行 |
| tasks/{taskID}/watch | 为当前成员保存关注起点和已读位置。个人更新从原始任务事件计算，[收件箱](workboard.md#关注任务和回顾决策)按当前成员权限汇总 |
| executors | 按当前账号和项目汇总最近 24 小时的执行端联系、排队和有效执行数 |
| checklist、dependencies、requests | 检查项、前置任务、答复和撤回 |
| runs、claim、heartbeat、events、cancel | 分派、领取、续约、提交证据与停止执行 |
| goals、reviews、knowledge | 目标关联与复查计划、人工评审和知识归档 |
| tasks/{taskID}/knowledge | 核对任务版本与知识版本，保存或移除同一项目内的知识引用。普通任务领取时读取保存的正文 |
| checks、checks/{checkID}/page | 站点验收与历史记录，按验收版本核对归档和首页响应摘要，在隔离页面中显示首页 |
| task-resources、evaluations | 借用与回收、对照评测 |
| evolutions、actions、graph | 创建和读取演化分析，检出历史提交，保存验证证据与阶段映射 |

### 项目与执行环境

| 地址 | 方法 | 行为 |
| --- | --- | --- |
| /healthz | GET | 返回进程健康状态 |
| /readyz | GET | 返回服务就绪状态 |
| /api/v1/version | GET | 返回 version 与 commit |
| /api/v1/auth/login | POST | 验证账号并建立持久化会话 |
| /api/v1/auth/logout | POST | 清除当前会话 |
| /api/v1/auth/session | GET | 返回当前登录账号与可见项目 |
| /api/v1/environment | GET | 返回当前实例与数据库版本，需要登录 |
| /api/v1/projects | GET、POST | 列出当前用户可见项目，创建项目并授予创建者 owner 角色 |
| /api/v1/projects/{projectID} | GET | 读取当前用户可访问的项目 |
| /api/v1/projects/{projectID}/resources | GET | 项目成员读取[资源状态](containers.md#项目资源状态)，包括活动版本、目标状态、各副本实际状态与最近操作 |
| /api/v1/projects/{projectID}/capacity | GET、PATCH | 项目成员读取项目额度、活动预留占用与剩余量；所有者调整项目额度 |
| /api/v1/projects/{projectID}/containers | POST | 所有者或开发者从不可变镜像摘要和可写数据卷声明创建容器，就绪后激活项目域名 |
| /api/v1/projects/{projectID}/containers/{containerID} | GET、PUT、DELETE | 项目成员查询容器；所有者或开发者更新环境变量或启动参数，或删除容器并释放资源 |
| /api/v1/projects/{projectID}/containers/{containerID}/stop | POST | 所有者或开发者撤销路由、停止容器并释放容量 |
| /api/v1/projects/{projectID}/containers/{containerID}/restart | POST | 所有者或开发者从最近配置再次启动容器并恢复路由 |
| /api/v1/projects/{projectID}/containers/{containerID}/logs | GET | 项目成员读取有字节与时间范围上限的标准输出与错误输出 |
| /api/v1/projects/{projectID}/containers/{containerID}/logs/stream | GET | 项目成员以 SSE 跟随标准输出与错误输出，断开后释放 Docker 连接 |
| /api/v1/projects/{projectID}/operations | GET | 按时间升序读取项目内操作 |
| /api/v1/projects/{projectID}/operations/{operationID}/cancel | POST | 所有者或开发者取消尚未就绪的容器启动，等待清理确认后返回取消与目标操作 |
| /api/v1/projects/{projectID}/members | GET、POST | 列出项目成员；所有者添加已有账号或更新 developer/viewer 角色 |
| /api/v1/projects/{projectID}/sites | GET | 项目成员按名称分页查询站点 |
| /api/v1/projects/{projectID}/sites/{siteName}/versions | GET | 项目成员分页查询指定站点的版本摘要 |
| /api/v1/projects/{projectID}/sites/{siteName}/versions | POST | 所有者上传 ZIP 并登记待激活版本 |
| /api/v1/projects/{projectID}/sites/{siteName}/versions/{versionID} | GET | 项目成员查询指定版本及其产物摘要 |
| /api/v1/projects/{projectID}/sites/{siteName}/versions/{versionID}/artifact | GET | 项目成员下载原始 ZIP 并读取内容摘要 |
| /api/v1/projects/{projectID}/sites/{siteName}/versions/{versionID}/publish | POST | 所有者绑定域名、激活首个就绪版本并获取 Gateway 地址 |
| /api/v1/projects/{projectID}/sites/{siteName}/publication | GET | 项目成员读取当前发布版本和修订值 |
| /api/v1/projects/{projectID}/sites/{siteName}/publication | DELETE | 所有者停止发布，移除公开路由并保留历史版本 |
| /api/v1/projects/{projectID}/sites/{siteName}/domains | GET | 项目成员读取当前公开域名 |
| /api/v1/projects/{projectID}/sites/{siteName}/domains | POST | 所有者为已发布站点添加一个域名 |
| /api/v1/projects/{projectID}/sites/{siteName}/domains/{hostname} | DELETE | 所有者移除指定域名 |
| /api/v1/projects/{projectID}/sites/{siteName}/versions/{versionID}/activate | POST | 所有者按当前修订值切换活动版本 |
| /api/v1/projects/{projectID}/postgres-bindings | POST | 所有者验证并登记 PostgreSQL 绑定 |
| /api/v1/projects/{projectID}/postgres-bindings/{name} | GET | 项目成员查询 PostgreSQL 绑定元数据和验证时间 |
| /api/v1/projects/{projectID}/postgres-bindings/{name} | PATCH | 所有者验证并切换 PostgreSQL 绑定用于新部署的凭据版本 |
| /api/v1/projects/{projectID}/s3-bindings | POST | 所有者验证并登记 S3 绑定 |
| /api/v1/projects/{projectID}/s3-bindings/{name} | GET | 项目成员查询 S3 绑定元数据和验证时间 |
| /api/v1/projects/{projectID}/s3-bindings/{name} | PATCH | 所有者验证并切换 S3 绑定用于新部署的凭据版本 |
| /api/v1/projects/{projectID}/secrets | GET、POST | 列出项目凭据元数据；所有者追加加密版本 |
| /api/v1/projects/{projectID}/secrets/{name} | GET | 列出项目凭据的版本元数据 |
| /api/v1/projects/{projectID}/secrets/{name}/versions/{version}/value | GET | 所有者读取指定版本的值 |
| /api/v1/projects/{projectID}/workers/{name}/deployments | POST | 所有者或开发者发布首个无状态 Worker，或准备候选版本，按 Idempotency-Key 复用操作 |
| /api/v1/projects/{projectID}/workers/{name}/scale | POST | 所有者或开发者设置活动无状态 Worker 的期望副本数，按 Idempotency-Key 复用操作 |
| /api/v1/projects/{projectID}/worker-deployments/{deploymentID} | GET | 项目成员查询版本、产物摘要、执行与 Operation 结果 |
| /api/v1/projects/{projectID}/worker-deployments/{deploymentID}/activate | POST | 所有者或开发者切换到就绪版本，同一版本重复提交返回原激活 Operation |
| /api/v1/projects/{projectID}/worker-deployments/{deploymentID}/stop | POST | 所有者或开发者停止指定活动或候选版本，撤回相应路由并保留持久数据 |
| /api/v1/projects/{projectID}/worker-deployments/{deploymentID}/restore | POST | 所有者或开发者校验历史版本的产物与绑定，创建新版本并通过激活流程恢复域名路由 |
| /mcp | MCP Streamable HTTP | 使用当前会话查询项目与操作、发布 Worker 和站点、部署容器及操作 Browser Run |

PostgreSQL 绑定按项目和名称存储。登记时引用本项目不可变的 Secret 版本。只有实际验证成功才保存元数据和验证时间。凭据值使用含有 `username` 与 `password` 的 JSON 对象。登记时连接指定数据库并执行 Ping，默认校验服务器证书与主机名。开发环境可使用回环地址连接本地无 TLS PostgreSQL。

项目所有者创建应用容器时可用 `postgres_binding` 引用同项目绑定。执行记录保存绑定名称和当时授权的 Secret 版本，停止后再次启动使用同一版本。应用通过 `CLOUDLET_POSTGRES_URL_FILE` 指向的只读文件读取连接 URI。管理 API、执行记录和容器环境变量只包含来源或文件路径。业务端点需要从容器网络可达，TLS 使用镜像的系统信任根验证主机名和证书。

S3 绑定按项目和名称存储。登记时引用本项目不可变的 Secret 版本。只有实际验证成功才保存元数据和验证时间。凭据值使用含有 `access_key_id`、`secret_access_key` 和可选 `session_token` 的 JSON 对象。登记时使用 AWS SDK 对指定桶执行 `HeadBucket`，成功表示所提供的凭据可以访问桶元数据。端点默认需要 HTTPS，开发环境允许回环 HTTP。

项目所有者创建应用容器时可用 `s3_binding` 引用同项目存储桶。容器从 `CLOUDLET_S3_CONFIG_FILE` 指向的只读 JSON 文件获取 `endpoint`、`region`、`bucket`、`access_key_id`、`secret_access_key` 和可选 `session_token`。端点需要从容器网络通过可信 HTTPS 访问。请在存储服务上为应用签发仅授权目标桶的凭据，由该服务执行桶和对象权限检查。执行记录与管理接口返回绑定名称和授权的 Secret 版本，重启复用该版本。

[全栈图片上传示例](image-upload-example.md)通过静态站点和带有这两种绑定的应用容器上传、存储和读取图片。

两组监听端口完成初始化后才开始接受请求。管理环境启动前验证数据库连接和迁移版本，就绪接口同时检查数据库连接，数据库不可用时返回 503。

Gateway 使用配置中的 `host` 匹配请求域名，匹配时忽略大小写、末尾句点和请求端口。同域路由按 `path_prefix` 匹配最长的完整路径段前缀，省略前缀等同于 `/`。域名存在路径前缀路由时，包含 `.` 或 `..` 段的请求路径返回 400。前缀使用绝对路径，非根前缀省略末尾斜杠。上游地址支持 HTTP 与 HTTPS，转发时保留匹配的请求路径和查询参数。一条路由可以有多个等价上游，Gateway 按请求顺序轮转选择，并为每个目标分别记录在途请求。没有匹配路由时返回 404，上游连接失败时返回 502。

启动配置独占其中声明的域名。由运维通过配置文件为这些域名设置根路由和路径前缀。部署控制器等内部调用方可以通过 Gateway 的 Go 接口为其他域名整体替换单上游或多上游动态路由。同一域名和路径前缀仅允许配置一次。新路由通过校验后才整体生效。每个请求使用开始转发时选定的上游，在途响应继续传输。移除某条上游后，`DrainProxy` 等待该目标上已选中的请求结束。

`internal/routes.Publisher` 按项目整体替换路由集合。PostgreSQL 使用 `route_snapshot` 版本行、`project_routes` 表和 `project_route_targets` 表保存项目、资源、域名、路径与有序上游。单上游路由继续直接读取 `project_routes.target`，多副本 Worker 路由在 `project_route_targets` 中保存全部就绪目标。发布事务先锁定版本行并检查域名归属，同一域名仅允许一个项目使用。移除该域名的全部路由后，其他项目可以使用。事务按 READ COMMITTED 执行，删除项目旧路由、写入新路由并递增快照版本。提交后读取一致快照并整体替换 Gateway 动态路由。启动时从数据库恢复。提交成功但应用失败时返回 `SyncError`，调用方可以再次执行 `Sync`。启动配置声明的域名不能用于动态路由。

`internal/sitehttp` 可通过 HTTP 提供已验证的只读站点文件系统，支持 GET、HEAD 和目录首页。缺少首页的目录返回 404。已发布站点与 HTTP 上游使用同一份 Gateway 快照，站点文件在进程内由该处理器提供。

上传静态站点 ZIP 时可通过 `X-Cloudlet-Site-Headers` 请求头提交 JSON 对象。配置与该版本一起保存，适用于该版本提供的文件，包括缓存验证响应。发布站点的 ETag 同时考虑文件内容和响应头配置。发布路由使用 ETag 进行缓存验证，文件时间在不同版本间可以相同。省略字段时继续使用平台默认缓存行为。配置示例为 `{"Cache-Control":"no-store","X-Content-Type-Options":"nosniff"}`。

| 支持的响应头 | 允许的值 |
| --- | --- |
| Cache-Control | `no-cache`、`no-store`、`public, max-age=N`、`public, max-age=N, immutable` 或 `private, max-age=N`，N 为一到七位非负十进制数字 |
| Content-Security-Policy | 非空、最长 2048 字节的可打印 ASCII 策略 |
| Referrer-Policy | `no-referrer`、`same-origin`、`origin`、`strict-origin` 或 `strict-origin-when-cross-origin` |
| X-Content-Type-Options | `nosniff` |
| X-Frame-Options | `DENY` 或 `SAMEORIGIN` |

字段名采用表中的写法，JSON 对象最多 4096 字节。未知字段、重复字段和无效值使上传返回 400。被拒绝的请求不登记站点版本，也不改变当前发布。

创建单个站点处理器时可通过 `Options.SPAFallback` 启用导航回退，默认关闭。启用后，接受 `text/html` 的页面导航访问不存在且末段无扩展名的路径时，返回站点根目录的 `index.html`。静态文件请求和已有但缺少首页的目录仍返回 404。回退候选路径通过 `Vary` 声明导航相关请求头。

站点列表按名称升序排列，版本列表按创建时间及版本标识降序排列。每页默认 50 条，最多 100 条。继续查询时将上一页返回的 `next_cursor` 传给同一接口。有新版本排在已读取位置之前时，它会出现在重新从首页发起的查询中。

静态站点以项目和名称确定身份。所有者使用 `Content-Type: application/zip` 上传，服务保存原始 ZIP，再展开并登记版本。上传体上限为 64 MiB，展开上限为 256 MiB，ZIP 中央目录在完整解析前检查 10,000 个成员的上限。解包前拒绝超过 255 字节的路径分量。成功响应返回版本标识、SHA-256 摘要、`ready` 状态和用于查询的 `Location`。`ready` 表示文件已准备就绪。

首次发布时，所有者提交一个不带端口的域名。服务先核对版本归属和入口文件，再在同一 PostgreSQL 事务中绑定域名根路由、记录激活版本并递增路由快照版本。快照生效后返回规范域名、版本标识和 Gateway 的 HTTP 地址。发布会保留该项目其他路由。启动配置保留的域名、其他项目已占用的域名和已有根路由均返回 409。相同版本和域名的请求可重试，首次发布接口拒绝切换已有发布的版本或域名。重启时从数据库恢复代理路由和静态站点路由。

项目成员可通过发布查询读取活动版本、主域名和修订值。所有者切换版本时提交 `expected_revision`。目标属于同一站点且入口文件就绪才可切换。切换保留域名、路由标识和历史版本，并在同一事务中更新活动引用、修订值与路由快照。对已生效版本的重复请求不推进修订值。若当前版本已经变更，使用旧修订值切换到其他版本会返回 409，客户端应先重新查询。

首次发布的域名为主域名。所有者可为同一站点添加其他域名，所有域名在同一事务中跟随活动版本更新。域名登记沿用项目路由冲突检查。每个站点最多绑定 16 个域名，包含主域名。移除主域名时，按域名排序选择剩余域名中的第一个作为新主域名，并推进发布修订值。移除最后一个域名返回 409。重试相同的添加或移除请求不会重复推进快照。

切换版本时可以提交 `expected_single_hostname`，要求站点只绑定指定域名。服务在路由快照锁内核对主域名和额外绑定，域名不符或存在别名时返回 409，保留当前版本。[执行端预览](agent-runner.md#自动发布单页预览)使用该条件，确保切换期间不会将新页面同时发布到其他域名。

停止发布在一个事务中删除站点的公开路由及其活动版本引用。网关同步后，原域名不再由该站点响应。历史版本仍可查询和重新发布。对已停止发布的站点重复调用返回 204，且不推进快照。

下载接口先验证项目成员权限和站点版本归属，再按版本摘要打开原始 ZIP 并流式返回。响应提供附件文件名、文件长度和 `Content-Digest`，并声明 `Cache-Control: private, no-store`。

管理环境通过 PostgreSQL 保存账号与会话，使用 bcrypt 校验密码，使用 SCS 管理 HttpOnly 会话 Cookie。会话最长有效期为 24 小时，空闲一小时后失效。读取会话时仅延长有效记录的空闲期限，退出或更换账号后，在途查询不能重新创建原会话。Cookie 名称包含实例名称，写入请求执行来源检查。开发账号经显式初始化流程创建，重复初始化保留已有密码。

默认 JSON 配置可独立运行静态 Gateway、健康检查和版本接口。完整管理环境通过 environment、instance、public_origin 和 CLOUDLET_DATABASE_URL 配置，缺少数据库或迁移版本不匹配时终止启动。账号接口需要已配置的管理数据库。

## 配置与生命周期

配置文件在启动时读取，未知字段、重复路由、无效地址或目标协议会阻止启动。使用 -config 指定配置文件。

API 与 Gateway 使用 HTTP 头读取超时和空闲连接超时。收到 SIGTERM 或 SIGINT 后停止接收连接，在十秒内等待已有请求完成。进程输出 JSON 日志。

## 静态文件验证与缓存

静态文件通过内容的 SHA-256 摘要生成强 `ETag`，文件修改时间可用时提供 `Last-Modified`。GET 和 HEAD 由 Go 标准库按 HTTP 顺序检查前置条件。`If-Match` 或 `If-Unmodified-Since` 的条件不满足时返回 412。通过这些前置条件后，`If-None-Match` 或 `If-Modified-Since` 命中时返回 304。412 响应声明 `Cache-Control: no-store`。HTML 每次使用前重新验证，其他静态文件可公开缓存 300 秒。处理器在文件元数据可识别变更时复用内容摘要，文件替换或内容写入会触发重新计算。提供不可变文件系统的调用方也可通过 `Options.Immutable` 启用摘要复用。

## 容量预留

`internal/capacity` 在 PostgreSQL 事务中同时检查主机预算和项目配额。`Reserve` 以执行标识为全局幂等键，登记 CPU 毫核、内存字节、实例数以及容器归属（环境、项目、资源、执行序号和镜像）；主机容量行和项目配额行按固定顺序加锁，因此多个项目共享同一主机预算时不会超额。活动预留的容器归属唯一，同一执行标识只能使用原归属重试，其他执行不能占用同一归属。`SetContainerID` 在容器创建后记录 Docker 容器标识。`Release` 在调用方确认执行与副作用清理完成后释放，重复调用保持幂等，已释放的执行标识不能再次预留；释放后的归属可以由新执行重新使用。`Usage` 汇总活动预留，执行结果不明时预留继续占用容量。写事务显式使用 READ COMMITTED，确保获得行锁后读取已提交的最新占用；`Usage` 使用 REPEATABLE READ 读取一致快照。降低主机容量或项目配额低于当前占用时返回冲突。

项目成员可通过 `GET /api/v1/projects/{projectID}/capacity` 查询项目额度、活动预留占用和剩余量。该接口在 REPEATABLE READ 只读事务中同时读取配额与占用，非成员请求返回 404。剩余量表示项目额度内的余量，实际启动同时受主机预算约束。

项目所有者通过 `PATCH /api/v1/projects/{projectID}/capacity` 调整 CPU 毫核、内存字节与实例额度。请求必须提供三个正整数；非所有者、非成员与非法单位分别返回 403、404 与 400。写事务锁定项目配额行后读取活动预留，新额度低于任一活动预留占用时返回 409，事务回滚，原额度与运行中的执行保持不变。成功响应在同一事务内返回新额度、活动占用和剩余量。未配置配额的项目在所有者首次调整时创建配额。

`internal/executions` 把容量预留接入 Docker 启动流程。`Start` 先按容器 CPU、内存与单个实例申请主机和项目容量，并在同一预留中持久化容器归属，预留成功后才创建并启动容器；容量不足时不会执行任何 Docker 操作。同一执行标识重试只能恢复原归属；更换归属、镜像或资源上限返回冲突，不会为同一预留创建第二个容器。创建失败时按确定性名称核对容器，没有容器才释放预留；存在本执行的容器时核对镜像与资源上限后恢复或复用。启动失败时先停止并删除已创建的容器，确认删除后才释放。清理或释放失败时保留预留并返回具体错误，避免平台超额分配。`Stop` 校验预留记录的主机、项目、容器归属和容器标识；记录标识存在而调用方标识不匹配时不会操作 Docker，也不会释放容量。尚未记录容器标识的预留按绑定归属查找，确认没有容器后释放。记录标识的容器已经不存在时同样按归属确认；找到其他标识时按归属清理但保留原绑定标识，使同一个 Stop 请求可以在释放失败后重试。重复停止保持幂等；已释放预留的重复停止直接返回，不按归属清理可能属于新执行的容器。确定性名称被归属标签不匹配的容器占用时，`Start` 和 `Stop` 返回归属错误并保留预留；运维需要先确认并移除该容器，再重试 `Stop` 释放容量。同一执行标识的并发启动和停止在进程内串行，执行结果不明时由调用方重试停止完成清理。主机预算由部署配置或上层管理接口扣除操作系统与固定服务后提供，容器按声明的上限申请剩余容量。

## 容器生命周期

`internal/containerpublish` 通过管理 API 创建 HTTP 容器。请求声明项目内名称、不可变镜像摘要、容器端口、公开域名、CPU 与内存，可选非 root 用户、命令、环境变量、就绪路径和一个数据卷声明。可写卷声明包含容器内绝对挂载路径和平台初始化的单段目录；只读卷声明包含挂载路径、`read_only` 和同项目源容器名称，卷名与源目录由平台从源容器派生，不接受客户端指定。可写卷名由实例、项目和容器名称确定性生成。镜像引用必须包含 `sha256` 摘要；标签引用、无效端口、无效域名、root 身份、越界就绪配置或无效数据卷在写入状态前返回 400。

服务在登记幂等 Operation 后保存不可变执行配置，按摘要准备镜像，创建或核对声明卷，登记项目初始配额并预留主机与项目容量。容量不足时不创建容器。预留成功后创建并启动真实容器，按 Docker 实际发布的回环端点和声明截止时间执行 HTTP 就绪探测。200 至 399 的最终状态视为就绪；超时、容器退出或端口未发布时不注册路由。就绪后在同一事务中登记活动执行、Docker 容器标识与项目路径路由，递增路由快照版本，再由共享 Gateway 发布器应用快照。快照生效后 Operation 才进入成功终态。

项目成员可以查询容器配置、最近执行、最近一次 Operation 与 Docker 观测到的实际状态。实际状态在读取时按执行标识和归属标签向 Docker Engine 观测，Docker 中没有对应容器时报告 `absent`，归属不一致返回 409。容器状态不允许的生命周期请求在登记后立即记录失败终态，详情查询返回这条失败操作，相同幂等键重试返回相同拒绝结果。确定失败时先停止并删除已创建容器，确认清理后释放容量，再记录失败原因与终态；清理或释放失败时保留容量和待处理执行。重复的幂等请求复用原 Operation，预登记阶段发生的名称或域名冲突也保留失败结果，已提交活动执行后的快照同步失败可以通过重复原请求完成。容器名称、域名和路由冲突返回 409。

配置更新先登记 Operation，再以当前执行的不可变配置为基础创建执行序号加一的新执行，只替换环境变量和命令；新执行复用镜像摘要、端口、域名、资源限制、健康检查、数据卷声明和绑定凭据版本，先预留容量、启动真实容器并完成 HTTP 就绪检查，之后在同一事务中切换活动执行与项目路由目标，再停止并删除旧 Docker 容器、释放旧容量并把旧执行记录为 `stopped`。旧执行记录与旧配置保留供审计，详情接口返回新的活动执行。激活前失败时删除新容器、释放新容量、把新执行记录为失败并保留旧活动执行和路由；激活提交结果不明时重新读取活动执行，只有确认指向新执行才继续收尾，否则保留新执行与容量等待重试。可写数据卷容器因单写者约束返回 409，只读卷容器可以更新。

停止先撤销该容器的项目路由并应用 Gateway 快照，使新请求不再进入容器；随后停止并删除真实 Docker 容器，确认清理后释放容量，并把执行和容器记录为 `stopped`。再次启动从最近保存的执行配置创建新的执行序号，重新完成镜像准备、容量准入、真实启动和 HTTP 就绪探测，再注册域名路由。删除在停止流程后移除执行记录和逻辑容器，查询返回 404，公开域名不再转发。配置更新、停止、再次启动和删除都使用 Operation 与幂等键，重复请求返回已确认结果；查看者返回 403，非成员返回 404，未完成创建返回 409。停止、更新或删除失败时保留容器、路由或容量中尚未确认清理的部分，同一幂等键可以继续重试。

项目成员可以通过日志接口读取容器最近的标准输出与错误输出。接口先按项目读取容器与活动执行，再通过 Docker 标签核对执行归属，之后才向 Docker Engine 请求日志。查询使用默认最近 15 分钟、最多 1 小时的时间窗口和最多 1000 行的末尾日志，返回的日志内容最多 64 KiB 或 2000 条记录。stdout 与 stderr 按 Docker 写入顺序分别标识；达到任一上限时标记截断。容器没有 Docker 执行、Docker 容器已不存在或归属不一致时返回 409，其他项目或非成员按不存在返回 404。

流式跟随复用同一权限与归属检查，先回放 `since` 与 `tail` 限定的末尾记录，再持续推送新记录。响应为 Server-Sent Events：`log` 事件包含流标识、消息与可选的截断标记，`end` 事件以 `container_stopped` 或 `stream_closed` 报告终态，流开始后的 Docker 错误使用 `error` 事件。单条记录最多解码 64 KiB，超出部分丢弃并标记截断。客户端断开时取消上下文并关闭 Docker 日志连接，单次写入受 30 秒期限约束，每 15 秒发送一次 keep-alive 注释。

可写数据卷由 `internal/containers` 创建和校验。卷携带环境、项目、资源和 `io.cloudlet.volume=writable` 归属标签；同一卷只允许一个运行中的执行，`container_executions` 的运行时唯一索引进一步约束独占写入。停止保留卷；再次启动核对并挂载同一卷，初始化目录不会删除已有数据；删除在容器停止后删除卷并确认不存在。创建失败且卷由本次创建时清理新卷，已有卷在失败重试中保留。数据卷声明与已有容器配置不一致时返回 409。

只读卷由同项目的源容器名称引用。服务在写入执行记录前读取源容器及其可写卷声明，要求源容器存在、不在创建中、声明的是可写卷，并按源容器归属核对 Docker 卷的环境、项目和资源标签。读取方执行记录保存源卷名、源目录、只读标记和源容器名称；Docker 挂载使用源目录的只读子路径，读取方不能创建、初始化或删除源卷。`container_executions_running_volume_idx` 只约束可写执行，因此读取方可以与源容器同时运行，而源容器仍是唯一写入者。读取方再次启动重新核对源容器和卷；删除读取方保留源卷，源容器在读取方仍挂载时删除会因 Docker 卷仍在使用而失败。读取方的运行身份需要能够读取源目录，通常与源容器使用相同用户。

控制器启动时按活动执行、容量预留归属和 Docker 标签接管运行中的容器。运行中的容器按镜像、资源上限、文件摘要和数据卷核对后保持原执行标识；实际回环端点变化时更新执行目标、路由目标与快照。容器被外部正常停止（退出码 0）时启动一次并完成就绪检查后恢复路由；异常退出（退出码非 0 或 OOM）且启用恢复预算时按预算创建新执行；就绪失败时撤销路由、释放容量并记录失败；容器不存在时撤销路由、释放容量并记录失败，不创建副本。启动命令失败、观测失败或配置不一致时终止启动并保留容量。

异常退出恢复使用与手动再次启动相同的新执行流程：复用最近保存的配置和数据卷，重新完成容量准入、镜像准备、启动、HTTP 就绪和路由切换。事件与对账只观测和判定，恢复按容器去重后在后台执行，控制器关闭时取消并等待。`container_recovery_budgets` 保存当前预算窗口，`container_recovery_attempts` 保存每次恢复的旧执行、新执行、结果和失败原因；失败的尝试同样消耗预算，控制器重启后继续使用同一窗口。窗口内达到 `max_restarts` 后撤销路由、删除旧容器、释放容量并把容器标记为 `failed`，保留数据卷；手动停止、再次启动、同名重新创建和删除会重置或删除预算。恢复预算关闭时，启动接管把异常退出容器标记为失败而不是原地启动。平台停止、再次启动和删除在等待服务锁前登记用户操作，恢复重新读取容器、执行和 Docker 状态后才操作，因此不会对已被接管的容器重复创建执行；没有用户标记的陈旧进行中生命周期操作会记录警告并按阶段置为失败后继续恢复。

控制器订阅本实例受管理容器的 Docker 事件，把退出与停止等实际状态写入执行观测记录；事件连接恢复后重新观测全部活动执行，补齐断线期间发生的退出。详情查询的 `actual_state` 仍按请求实时观测 Docker，观测记录用于控制器内部对账，并作为异常退出恢复预算的触发依据。

当前支持容器的创建、环境变量与启动参数的在线更新、取消尚未就绪的启动、停止、再次启动、删除、一个声明式可写数据卷、引用同项目源容器只读卷的挂载、有上限的日志读取与流式跟随、按 Docker 观测实际状态与最近操作的详情查询、Docker 事件观测与断线对账、控制器重启接管、按有限预算自动恢复异常退出的容器，以及启动核对报告缺少资源记录的遗留容器并隔离其路由。项目级执行网络、卷、对象和凭据隔离通过实际依赖验证；遗留容器只报告和隔离路由，不自动清理容器、数据卷或容量；修改镜像尚未接入，可写数据卷容器不能在线更新配置，旧执行记录保留供审计。

## 执行环境

`internal/workerpublish` 以固定 workerd 发布单文件 ES Module，入口为 `index.mjs`。每个执行预留 1000 CPU 毫核、256 MiB 内存与一个实例，容器同时限制为 128 个进程和 1024 个文件句柄。模块与 workerd 配置经过 Artifact 同步写入后登记不可变版本。普通环境值与凭据值也按摘要保存在产物目录，部署记录保存名称到摘要的引用，使同一版本可以重建多个副本。预留成功后才运行预检，再以非 root 用户启动安装了只读代码文件的容器。真实回环端点的 GET `/` 返回 200 至 399 后，在同一 PostgreSQL 事务内提交活动版本、执行标识和域名路由，保留项目内其他路由。Gateway 快照生效后，Operation 才进入成功终态。

Worker 部署清单按摘要保存并记录在版本中。清单包含模块摘要、配置摘要、兼容配置、环境变量值摘要、项目凭据版本与 Durable Object 声明。恢复已退役的无状态版本时，服务读取并校验模块、配置、清单和每个绑定产物，重新生成 workerd 配置并与记录的配置摘要核对，再创建新的不可变版本。容量准入、真实预检、启动、HTTP 就绪检查和路由切换复用发布流程。路由提交后 Gateway 同步快照，等待旧版本在途请求完成后停止旧执行。产物或绑定缺失时，服务在创建新版本前返回 422，现有活动版本和容量保持不变。升级前没有清单的版本仅在能重新生成相同配置摘要时恢复。

活动中的无状态 Worker 可以显式设置 1 至 64 个副本。扩容先创建待启动执行并完成全部容量预留，再启动真实 workerd 并等待每个新副本就绪，全部通过后才在一个事务中登记就绪目标、期望副本数和路由快照。任一新增副本失败时，服务停止并删除本次创建的全部新容器，确认容量释放后记录失败，原活动版本继续服务。缩容先从路由快照移除多余目标并应用 Gateway，随后等待被移除目标上的在途请求结束，再停止并删除容器。Durable Object Worker 只有一个写入所有者，超过一个副本的请求返回 409。

平台通过 `workers` 配置显式设置产物目录、主机预算与项目初始配额，已有配额保持原值。配置或 Docker 依赖不可用时终止启动。PostgreSQL 会话锁约束同一主机的 Worker 控制器，连接失效后取消正在执行的发布与扩缩容、拒绝新操作并报告就绪失败，已有执行继续运行。模块预检、启动或就绪失败时先确认新增容器删除，再释放容量并记录失败原因。激活或扩缩容提交结果不明时核对已提交的期望版本与副本数，确认提交前不删除仍可能属于新状态的容器。活动版本、副本数或路由提交后发生快照同步错误时，重复原请求可以完成同步和操作收尾。

控制器启动时在应用 Gateway 快照前核对本主机容量预留关联的 Worker 执行。未完成预检或准备阶段的候选执行通过归属、镜像、资源上限、项目网桥和 HTTP 就绪检查后，控制器接管容器。已有活动版本时，候选版本恢复为 `ready` 并完成原发布 Operation，首版部署继续完成激活。候选缺失、配置不一致或就绪失败时，控制器先确认容器删除和容量释放，再把部署和 Operation 记录为失败，活动版本和路由保持不变。已提交的激活继续完成旧执行排空和停止，尚未提交的激活在候选核对通过后重试路由切换。

Workers 集成 workerd，支持原生 Durable Object SQLite 绑定和同项目 Worker 服务绑定。真实运行时测试验证对象隔离、跨版本服务引用和重启后的持久化。服务绑定由不可变部署保存目标 Worker 标识，调用方通过 workerd 外部服务访问带有实例令牌的内网 Gateway，目标激活或恢复版本后继续使用当前活动路由。workers.Preflight 使用固定 workerd 在发布前验证模块载入和初始化阶段。容器管理使用 Docker Engine API。internal/containers 按不可变摘要准备镜像，核对本地镜像报告的摘要后才用于创建容器，已缓存且摘要一致的镜像直接复用。适配器提供创建、启动、观测、停止和删除受管理容器的操作，按环境、项目、资源和执行序号写入归属标签与确定性名称，在启动、观测、停止和删除前核对名称和标签，并可按确定性名称查找已有容器。published 模式在启动后读取实际发布的回环端口，并可按实际发布的回环端点、接受状态码与截止时间等待 HTTP 就绪。network 模式加入该项目的平台管理 bridge 网络，为执行注册稳定的网络别名，并读取容器在该网络中的实际地址与端口。超时、容器退出或端点未发布时返回失败观测。`containers.ProbeHostLimits` 读取 Docker Engine 报告的主机信息，按 CPU CFS 配额与周期、内存、PIDs 和 nofile 报告宿主支持范围。真实 Docker 验收在受限容器中运行有限负载，核对各项触发结果与清理。internal/executions 在该适配器之上完成容量准入、失败清理与确认释放。容器管理 API 与 Gateway 注册由 internal/containerpublish 接入，Worker 由 internal/workerpublish 接入。Browser Run 复用容器生命周期，并通过 Playwright 实现浏览器操作。

项目网络由 `internal/containers` 按环境和项目生成确定性名称，写入环境、项目、component=runtime 和 resource=network 归属标签。`EnsureNetwork` 返回已有网络或在不存在时创建，同一项目已存在其他名称的管理网络时返回冲突而不是创建第二个网络。`FindNetwork` 和 `RemoveNetwork` 只接受规范名称与全部归属标签均匹配的网络，未管理网络或其他项目的网络返回 `ErrNetworkNotOwned`。容器 `Create` 在创建前后、`Start` 在启动前核对网络存在、bridge 形状、规范名称与项目标签；网络缺失返回 `ErrNetworkNotFound`，归属不符返回 `ErrNetworkNotOwned`。`RemoveNetwork` 在删除前列出包括已停止容器在内的全部引用，仍有容器时返回 `ErrNetworkInUse`，删除后再次核对网络已不存在。

新建应用容器和 Worker 执行共享所属项目的受管理网桥。Gateway 继续使用宿主回环端口提供公开路由。项目成员会话只授权其所属项目的管理操作。私有运行时地址、网络别名和持久化卷绑定按项目分隔。控制器在恢复公开路由前核对旧执行的项目网桥归属，清理未隔离的执行、释放容量并撤销其路由，同时保留应用数据卷和 Durable Object 数据。项目所有者可重新启动应用，或使用新的幂等键重新发布 Worker，在项目网桥上恢复服务。执行服务自动回收无运行或已停止容器引用的自动分配网桥。

执行单元、配额、隔离、状态恢复与独占交接遵循执行环境设计。对应模块完成时，同步提供 [真实业务验收](testing.md)。
