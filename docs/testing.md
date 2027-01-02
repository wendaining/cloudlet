# 测试与验收

所有 HTTP、数据库、容器与页面流程使用实际依赖。运行完整检查前执行 make setup，并确认本机 Docker 可以访问。

| 命令 | 检查范围 |
| --- | --- |
| npm run lint:docs | Markdown、链接与入口文档长度 |
| npm run lint:config | JSON、YAML、Issue 表单与 Actions 约定 |
| npm run lint:tooling | 脚本语法、ShellCheck、配置文件与真实端口检查 |
| make test | Go race 测试、真实 HTTP、Gateway 转发与服务停止 |
| make test-integration | Docker 中的 PostgreSQL 迁移、账号、会话、项目与成员角色、操作记录、项目凭据、路由快照、容量预留、容器容量准入、项目容量查询与额度调整、就绪检查、workerd 执行与中断恢复、管理 API 容器创建、配置更新、Gateway 访问、停止/再次启动/删除、控制器重启接管、可写数据卷持久化、只读卷共享、Docker 事件观测与断线对账、异常退出恢复预算以及容器日志读取与跟随，以及容器启动、观测、HTTP 就绪探测、配额触发、停止与删除、取消尚未就绪的启动与清理确认 |
| make web-check | TypeScript、ESLint、Prettier、Vite 构建与接口生成一致性 |
| make dev-check | 真实本机进程、数据库、热重载、完整停止、多实例与失败清理 |
| make test-e2e | 真实 Chromium 在桌面和手机尺寸下完成登录、刷新和退出 |
| make generate-check | Go 接口生成结果与契约的一致性 |
| make container-check | Go 镜像构建、实际启动、CLI、路由与正常退出 |
| make check | 执行格式、静态检查、测试、构建、依赖审计与上述本地集成检查 |

make generate 从 api/openapi.yaml 同时生成 Go 类型、Gin 接口、客户端和前端类型，生成文件随实现提交。Go 和前端的检查分别比较临时生成结果。

静态站点分页集成测试通过管理 API 上传真实 ZIP，验证站点和版本各读取两页、相同创建时间的版本排序、翻页期间新增版本，以及不同项目之间的隔离。

```sh
go test -race -count=1 -tags=integration -run '^TestStaticSiteListsHTTP$' ./internal/database
```

## 开发流程验证

Gateway 域名验收构建并启动实际管理服务，以真实站点文件作为 HTTP 上游。用例验证域名大小写、末尾句点与端口规范化，GET 与 HEAD 正常转发，未知域名返回 404。停止上游后，该域名返回 502 并记录失败域名，其他上游继续可用。

```sh
go test -race -count=1 -run TestGatewayDomainRoutingAcceptance -v ./internal/server
```

静态站点首次发布使用真实 PostgreSQL、管理 API 和 Gateway 验证。测试先上传真实 ZIP，再通过管理 API 激活版本并经 Gateway 读取首页和资源，同时检查未激活版本的资源、域名冲突、跨项目权限、重复请求和路由恢复。

```sh
go test -race -count=1 -tags=integration -run '^TestFirstStaticSitePublicationHTTP$' -v ./internal/database
```

开发流程测试创建独立配置与随机可用端口，通过与成员相同的开发入口运行 Go、Vite 和 PostgreSQL。测试验证同名控制器拒绝重复启动、错误的 reset 确认不会停止服务、真实 API 登录和 Gateway 转发。

热重载检查在测试期间创建独立 Go 源文件，验证实际后端进程更换、会话保留，以及受管理 PostgreSQL 执行容器保持原始启动时间。随后验证真实编译错误会停止旧后端，修复源码后服务恢复。测试完成后删除该源文件。

完整停止验证端口释放、执行容器停止、数据库数据保留和再次启动后的登录会话。多实例检查验证一个实例停止后另一个实例继续提供服务。迁移版本不兼容时验证启动失败与资源清理。

页面测试使用独立环境，验证错误密码、登录成功、刷新后的会话、退出和页面宽度。截图与失败记录位于 .local/playwright，环境日志与配置位于 .local/checks 和各测试实例目录。

测试结束后清理所属容器、网络与数据卷。镜像缓存继续复用。文档检查独立于代码、数据库和浏览器流程。

## 容量预留验收

容量预留使用真实 PostgreSQL 验证同一事务内的主机与项目额度检查。

```sh
go test -race -count=1 -tags=integration ./internal/capacity
```

用例并发申请最后一份容量，确认只有一个请求成功；同一执行标识重复申请只产生一条活动预留；不同项目共享主机预算；释放后其他项目可以重新申请；已释放标识不能再次预留；配额低于当前占用时返回冲突。容器绑定用例验证执行标识与归属双向唯一、不同归属复用执行标识返回冲突、容器标识记录与重复记录幂等、无绑定预留补充绑定，以及释放后归属可以由新执行重新使用。回归用例将数据库默认隔离级别设为 REPEATABLE READ，验证写事务仍显式按 READ COMMITTED 读取最新占用，并发申请最后一份容量仍只有一个请求成功。

## 容器容量准入验收

容量准入使用真实 PostgreSQL 和 Docker 验证预留先于容器启动，以及确认清理后才释放容量。

```sh
go test -race -count=1 -tags=integration ./internal/executions
```

用例在四核四 GiB 主机预算下预占三核三 GiB 与三个实例，再并发提交八个一核一 GiB、单实例的容器启动请求。只有一个请求成功，其余返回容量不足且没有创建容器；成功启动的固定镜像通过实际发布的回环端口返回预期页面。仅停止容器时预留保持活动；停止并删除容器后容量恢复，后续申请可以再次成功。无效镜像导致创建失败时释放预留且不留下容器；无效用户使 Docker 启动失败时清理容器并释放预留。同一执行标识的并发启动只创建一个容器，并只扣减一次容量。同一执行更换归属或镜像、不同执行复用同一归属都会被拒绝；错误容器标识不会释放容量，绑定容器被外部删除后按归属确认清理。尚未记录容器标识的预留可以在确认没有容器后释放；替换容器清理后释放失败时，原 Stop 请求仍可使用原容器标识重试。256 至 512 字节的摘要固定镜像可以通过准入；Docker 创建失败时正常释放预留。生命周期用例使用真实 PostgreSQL 与 Docker，纯逻辑单元测试只覆盖构造与请求校验、绑定映射和复用配置比较。

## 容器创建与生命周期验收

使用真实 PostgreSQL、Docker、管理 HTTP API 与 Gateway 验证容器创建、就绪、公开访问、停止、再次启动和删除。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run TestContainerPublicationHTTP -v ./internal/containerpublish
```

用例创建真实项目与成员，验证查看者 403、非成员 404、未登录 401、缺少幂等键与无效请求 400。使用 configs/images.json 中固定镜像和摘要创建容器，核对 201 响应、Operation 成功、Docker 容器运行、归属标签、非 root 用户、CPU、内存、进程与文件句柄限制和回环端口。通过 Gateway 使用大小写与末尾句点变化的域名访问容器，核对实际 HTTP 响应。重复幂等请求返回 200 且不创建第二个容器；更换请求内容、容器名称或域名冲突返回 409，同名冲突和域名冲突使用同一幂等键重试时返回原失败结果。使用会立即退出的命令验证 422、失败原因、容器删除与容量释放；超额 CPU 返回 429 且不创建容器。查询接口验证项目成员可读、非成员返回 404。

生命周期用例停止活动容器，核对公开域名返回 404、Docker 容器已删除、执行和容器状态为 `stopped`、数据卷保留、项目容量释放；重复同一幂等键停止返回相同状态。再次启动后核对新的执行序号和 Docker 容器、公开域名恢复响应、容量重新占用，并读取停止前写入数据卷的原数据。删除后核对公开域名和查询均返回 404、Docker 容器和数据卷不存在、容量释放；重复同一幂等键删除返回 204。查看者调用生命周期接口返回 403，非成员返回 404。

数据卷用例核对 Docker volume 的平台生成名称、环境/项目/资源/卷类型归属标签；以另一项目归属调用卷校验返回 `ErrNotOwned`，确认其他容器不能取得同一可写卷；数据库集成测试验证第二个运行中的执行不能绑定同一卷，而只读执行可以与源容器同时运行。创建失败和容量不足时清理本次新建卷；停止保留卷，再次启动读取原数据。

只读卷用例在真实 Docker 中创建源容器并写入文件，再创建引用源容器的只读容器。核对读取到原内容、只读挂载写入失败、源卷内容不变、响应包含源容器与只读标记；停止并再次启动只读容器后仍能读取。删除只读容器后源卷保留。不存在的源容器、没有可写卷的源容器、另一项目的源容器和缺少源容器名称的请求返回 422 或 400，且不留下执行记录。适配器级用例直接验证 Docker 挂载的只读标记与源目录子路径。

```sh
go test -count=1 -tags=integration -run '^TestAdapterReadOnlyVolume$' -v ./internal/containers
```

测试结束后清理所属容器。镜像缓存继续复用。

### 容器启动取消验收

使用真实 PostgreSQL、Docker 与管理 HTTP API 验证取消尚未就绪的容器启动。测试镜像先等待 30 秒再启动 nginx，就绪期限为 30 秒。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run '^TestContainerStartCancellationHTTP$' -v ./internal/containerpublish
```

用例在创建请求等待就绪期间从项目操作列表取得进行中的 `container.create:slow`，等待真实 Docker 容器创建且容量已预留后调用取消接口。核对取消返回 200、取消 Operation 成功、目标 Operation 为 `failed`、容器与执行为 `failed` 且失败原因包含“取消”；创建请求返回 409，Docker 容器已删除，项目容量占用归零，项目路由未登记且公开域名返回 404。用例还验证同一幂等键重复取消返回相同结果、取消已经成功创建的容器返回活动状态、取消停止等其他操作返回 409、查看者 403、非成员和其他项目 404、未登录 401、缺少幂等键与非法操作标识 400 或 404。单元测试覆盖参数校验、取消目标解析、在途取消表的登记与待处理标记、失败原因替换和轮询超时路径。

### 容器配置更新验收

使用真实 PostgreSQL、Docker、管理 HTTP API 与 Gateway 验证环境变量或启动参数的在线更新。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run '^TestContainerConfigUpdateHTTP$' -v ./internal/containerpublish
```

用例创建读取环境变量的真实 nginx 服务并通过 Gateway 确认响应为 A。发送新幂等键的更新请求改为 B 后，核对返回的新执行序号为 2、执行状态为 `running`、Operation 成功、公开响应变为 B，旧执行记录为 `stopped` 且保留 A 的配置，旧 Docker 容器已删除，项目容量净占用仍为一个实例。使用同一幂等键和请求重试返回同一执行且不创建第三个执行；相同幂等键更换请求内容返回 409。以会立即退出的新命令更新时返回 422，核对新执行记录为 `failed`、新 Docker 容器已删除、新容量释放、旧执行仍为活动执行且公开响应仍为 B。随后再次成功更新为 C，核对失败候选保持 `failed`、真正的前驱执行变为 `stopped` 且其 Docker 容器已删除、公开响应为 C、项目容量仍为一个实例。可写数据卷容器更新返回 409 且配置不变，只读卷容器更新成功并在新执行中保留只读卷声明。查看者返回 403、非成员返回 404、未登录返回 401、缺少幂等键或非法环境变量返回 400。

### Docker 事件与状态对账

```sh
go test -count=1 -tags=integration -run '^TestContainerEventObservation$' ./internal/containerpublish
```

用例在真实 PostgreSQL 与 Docker 中创建容器，平台外停止后等待执行观测记录变为 `exited`；再模拟断线期间漏掉事件并重新对账，确认观测记录仍为 `exited` 且生命周期状态保持 `running`。详情查询的 `actual_state` 仍由实时 Docker 观测返回。

## 容器异常退出恢复预算验收

使用真实 PostgreSQL、Docker 与 Gateway 验证异常退出后的有限自动恢复。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run 'TestContainerRecovery(BudgetExhaustion|SurvivesControllerRestart|FailureCleanup|BudgetResetOnRecreate|FinalizesStaleLifecycleOperation)' -v ./internal/containerpublish
go test -race -count=1 -tags=integration -run '^TestContainerTakeoverFailsAbnormalExitWithoutBudget$' -v ./internal/containerpublish
go test -race -count=1 -tags=integration -run '^TestStaleContainerLifecycleOperations$' -v ./internal/database
```

用例使用固定 nginx 镜像和会先通过就绪检查再以非零状态退出的命令，真实 Docker 容器按 `containers.restart_budget` 恢复。预算耗尽用例核对每次恢复创建新的执行序号与 Docker 容器、尝试次数与窗口起点稳定、达到上限后容器为 `failed`、公开域名返回 404、容量释放、数据卷保留且不再创建容器；随后手动再次启动确认预算重置，再手动停止确认平台停止不会触发恢复。同名创建用例在预算耗尽后用新的幂等键重新创建同名容器，确认第一次崩溃从尝试 1 开始。控制器重启用例在恢复一次后关闭控制器，等待容器退出后重新启动，确认重启接管按同一预算创建新执行、窗口没有重置并最终耗尽。恢复失败用例让新执行在就绪检查前退出，确认新容器被删除、容量释放、数据卷保留，尝试、执行、容器与 Operation 都记录失败原因，并且停止后的容器不会被自动重试。陈旧操作用例在容器内直接登记一条进行中的停止 Operation，确认恢复记录警告、把该 Operation 置为失败后仍创建新执行。关闭预算用例确认 `max_restarts=0` 时重启接管把异常退出容器标记为失败、撤销路由、释放容量并保留卷，不原地启动。数据库用例验证陈旧生命周期操作的列举、按阶段 CAS 置失败、保留首个失败原因以及不覆盖已完成操作。

单元测试覆盖预算窗口边界（恰好第 N 次、窗口到期、时钟回退）、退出判定（非零退出码、OOM、正常退出）、状态守卫（用户操作、非活动执行、其他 Docker 容器）、不可取消的收尾上下文、恢复最小间隔和配置校验。

## 容器重启接管验收

使用真实 PostgreSQL、Docker 与 Gateway 验证管理控制器重启后接管原容器。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run TestContainerTakeoverAfterControllerRestart -v ./internal/containerpublish
```

用例创建普通容器和绑定 PostgreSQL 的容器，记录 Docker 容器标识、执行标识、卷中数据和公开响应。关闭控制器并用新的 Gateway 重新启动后，核对两个容器均被接管：Docker 容器标识与启动时间、执行标识和容量占用不变，Docker 中每个资源只有一个容器，公开域名继续返回原内容，卷中数据仍可读取。用例先删除已记录的路由，再在容器停止期间改错执行目标和路由目标，确认接管从 Docker 实际发布的回环端点恢复路由与目标。使用另一个实例启动控制器，确认不会接管或修改本实例的容器。外部停止容器后重启控制器，确认平台启动同一容器并恢复路由；删除 Docker 容器后重启控制器，确认不创建副本、公开域名返回 404、容量释放、容器记录为 `failed` 且数据卷保留，随后再次启动可以从原卷创建新执行。

## 遗留容器报告验收

使用真实 PostgreSQL、Docker 与 Gateway 验证启动核对报告缺少资源记录的受管理容器并隔离其路由。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run '^TestContainerOrphanReportAndRouteIsolation$' -v ./internal/containerpublish
go test -race -count=1 -tags=integration -run '^TestAdapterListsAndObservesManagedContainers$' -v ./internal/containers
```

用例创建带本实例标签的已记录容器，以及运行、已停止、项目标签无效和另一实例的受管理容器。为运行中的遗留容器写入项目路由后调用报告，确认报告只包含本实例的三个遗留容器，状态分别为 `running`、`exited` 和标签错误；确认运行中遗留容器的项目路由被删除、已记录容器的路由保留且公开域名继续响应、遗留容器与另一实例容器仍在运行。重新写入遗留路由并重启控制器，确认启动核对在新 Gateway 接受请求前完成报告和路由隔离，日志包含项目、资源与 Docker 容器标识。适配器用例核对列表包含已停止容器、排除另一实例容器，并按环境标签观测运行和退出状态。

## 容器日志验收

使用真实 Docker、PostgreSQL、管理 HTTP API 与 Gateway 验证容器日志读取、时间与字节上限以及项目隔离。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run 'TestAdapterLogs' -v ./internal/containers
go test -race -count=1 -tags=integration -run '^TestContainerPublicationHTTP$' -v ./internal/containerpublish
```

适配器用例启动同时写入 stdout 和 stderr 的真实容器，核对两个流、末尾行数、未来时间窗口和缺失容器的错误，并用超过 64 KiB 的输出验证字节上限与截断标记。管理 API 用例在真实 PostgreSQL 与 Docker 中创建容器，使用可区分的多行日志验证 `tail=2` 只返回最后两行，并用收窄的 `since`/`until` 窗口验证过滤结果；同时验证查看者和开发者可以读取、非成员和其他项目的容器返回 404、未登录返回 401、非法时间范围与行数返回 400、停止后返回 409、再次启动后恢复读取，以及响应设置 `Cache-Control: no-store`。测试结束清理所属容器。

### 跟随日志验收

跟随日志使用真实 PostgreSQL、Docker 与管理 HTTP API 创建每秒写入 stdout 和 stderr 的容器，再由 SSE 客户端读取事件流。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run '^TestContainerFollowLogsHTTP$' -v ./internal/containerpublish
```

用例核对 `Content-Type` 为 `text/event-stream`、`Cache-Control` 为 `no-store`，事件中同时出现 `stdout` 与 `stderr`，且同一流的写入序号连续。测试通过包装 Docker 客户端传输层统计跟随日志连接：取消客户端请求后连接计数回到零，确认断开立即释放 Docker 连接。再次跟随并停止容器后，核对 `end` 事件的原因为 `container_stopped`、流随后结束，并确认停止后的新请求返回 409。用例同时验证查看者可以跟随、非成员与跨项目 404、未登录 401、非法 `since` 与 `tail` 返回 400。

适配器级跟随用例直接读取真实 Docker 流，核对回放内容与快照日志逐条一致、`tail=1` 只回放最后一条、上下文取消后 `Next` 及时返回，以及容器停止后 `EndReason` 报告 `container_stopped`。

```sh
go test -race -count=1 -tags=integration -run '^TestAdapterFollowLogs$' -v ./internal/containers
```

## 项目容量查询验收

项目容量查询使用真实 PostgreSQL 和 HTTP 管理 API，验证项目成员读取项目额度、活动预留占用与剩余量。

```sh
go test -race -count=1 -tags=integration ./internal/controlplane
```

用例创建两个实际预留，确认查询结果等于两项之和；释放其中一项后再次查询，确认占用减少且剩余量增加；查看者可以读取，非成员、未知项目和未配置配额返回 404，未登录返回 401。接口在 REPEATABLE READ 只读事务中读取配额和占用，两个值来自同一快照。剩余量只表示项目配额内的余量，不表示主机当前余量。

## 项目额度调整验收

项目额度调整使用真实 PostgreSQL、HTTP 管理 API 和实际 Docker 容器，验证所有者提高或降低额度、拒绝低于活动占用的设置，以及拒绝非法单位。

```sh
go test -race -count=1 -tags=integration -run 'TestProjectCapacityAdjustment' -v ./internal/controlplane
```

数据库用例先创建实际预留，确认所有者可以调高额度并取得同一事务内的额度、占用与剩余量；把 CPU、内存或实例额度分别降到占用以下时返回 409，额度与活动预留保持不变；额度等于占用时允许设置且剩余量为零；释放预留后可以继续降低。未配置配额的项目可以由所有者首次设置；查看者、开发者、非成员和未登录请求分别返回 403、403、404 和 401；零值、负值、缺失字段、小数、字符串、未知字段和多余 JSON 内容返回 400。并发降低额度与申请容量的用例确认两者恰好一个成功，最终占用不会超过额度。真实容器用例通过 `internal/executions` 启动固定 nginx 镜像，把额度调高后调低到容器占用以下，确认接口返回 409 且容器继续运行；停止并删除容器后才允许继续降低额度。

## 项目凭据验收

项目凭据使用真实 PostgreSQL 和 HTTP 管理接口验证。

```sh
go test -race -count=1 -tags=integration -run TestProjectSecrets ./internal/database
```

用例保存同一凭据的两个版本，检查元数据接口只返回名称与版本信息，数据库密文不包含明文，日志不包含凭据值。所有者通过值接口读取明文，其他成员收到 403，非成员收到 404。重新连接数据库和重启管理接口后使用同一平台密钥读取版本。交换版本密文后认证失败，非规范项目 UUID 可以规范读取。错误平台密钥阻止写入和服务启动，原版本序列保持不变。不存在或仅属于其他项目的凭据名称与版本返回 404。请求覆盖 ASCII、JSON 转义和多字节字符的 65536 字节边界。并发创建同一凭据的版本时，版本号保持唯一且连续。

## 路由快照验收

项目路由使用真实 PostgreSQL、HTTP 上游和 Gateway 验证。

```sh
go test -race -count=1 -tags=integration ./internal/routes
```

用例发布两个项目的路由并分别访问，移除一个项目后另一个继续可用。跨项目在同一域名下发布不同路径前缀时返回冲突，失败发布保留原路由与快照版本。并发申请同一域名时只有一个项目成功，全部路由移除后其他项目可以使用该域名。启动配置域名不能用于动态路由，拒绝后快照版本不变化。新建 Publisher 从数据库恢复路由。并发发布多个项目后全部路由可访问。

进程恢复用例构建并启动实际管理服务，访问两个项目的域名。停止并重启进程后，两条路由继续可用。撤销一个项目的路由后再次启动，另一个项目仍可访问。

## workerd 集成验证

Worker 首发与版本激活验收使用真实 PostgreSQL、Docker、workerd、管理 HTTP 接口与 Gateway。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run TestWorkerPublicationHTTP -v ./internal/workerpublish
```

用例通过项目会话发布真实 ES Module，核对公开 HTTP 响应、不可变产物摘要、容器归属与资源限制。验证所有者与开发者发布、查看者只读、跨项目拒绝、共享客户端调用和并发幂等。项目凭据用例在真实 PostgreSQL 中创建同一名称的两个版本，分别绑定到两个 Worker 并通过 Gateway 读取各自的值；候选版本绑定新版本并激活后，旧部署仍保留原版本引用。用例同时验证幂等重放、跨项目与未知版本返回 404、重名和与 `environment` 冲突返回 400、超过 Worker 绑定上限的凭据值返回 400，以及响应和拒绝信息不包含凭据明文。未完成发布的 409 响应提供已登记版本的 `Location`。另一项目在候选 Worker 准备期间实际发布同域路由，验证激活冲突的 409 响应可通过 `Location` 查询失败版本，容器与容量已经释放，已发布的项目路由继续响应。版本登记前的冲突省略查询地址。语法、初始化、就绪、容量与真实存储权限错误保留原始原因，确认失败执行停止后释放容量。重建控制器后查询原版本并访问原执行。真实终止 PostgreSQL 控制连接后，新发布被拒绝，已有 Worker 继续响应。

## Worker 历史版本恢复验收

恢复使用真实 PostgreSQL、Docker、workerd、管理 HTTP 接口与 Gateway 验证。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run TestWorkerDeploymentRestoreHTTP -v ./internal/workerpublish
```

用例发布带环境变量和项目凭据版本的历史版本 A，再发布并激活版本 B。恢复 A 后，用例核对公开响应恢复为 A，旧版本 B 容器被删除，项目只占用一个实例，历史查询的活动版本指向新版本，相同幂等键返回原版本且不增加执行记录。用例继续验证查看者返回 403，非项目成员返回 404，未认证返回 401，无效幂等键返回 400，活动版本和幂等键冲突返回 409。删除历史环境变量产物或项目凭据绑定后，恢复返回 422，当前活动版本继续提供响应且不创建新执行。升级前没有部署清单的版本在配置可重新生成时仍能恢复。共享客户端调用恢复接口并验证重试复用结果。

通过管理 API 发布一个带 SQLite Durable Object 的 Worker，用 Gateway 分别写入和读取两个对象，验证对象隔离与事务回滚。通过 Docker 重启同一执行后，从 Docker 观测到的实际回环端点读取对象，验证对象标识和已提交值保持一致。

`TestWorkerServiceBindingHTTP` 使用真实 PostgreSQL、Docker、workerd 与 Gateway 部署同项目目标 Worker 和调用方。调用方通过 `env.BACKEND.fetch()` 访问固定目标域名，验证路径、查询、方法、请求体和目标版本响应。目标 Worker 激活候选版本后，不重新部署调用方即可返回新版本。测试还验证跨项目目标返回 404、不可用目标返回 409、绑定名称冲突返回 400，以及公开部署元数据不暴露内网 Gateway 地址或令牌。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run '^TestWorkerServiceBindingHTTP$' -v ./internal/workerpublish
go test -race -count=1 -tags=integration -run '^TestWorkerdServiceBindingForcesTargetHost$' -v ./internal/workers
```

使用当前 Docker 连接单独验证 Worker 运行配置。

预检用例使用真实 workerd 验证模块成功、语法错误、初始化错误和缺失静态依赖。顶层输出超过 5 MiB 后，成功模块仍返回 ready，初始化错误保留对应阶段和末尾诊断。

## Worker 多副本验收

无状态 Worker 的副本扩缩容使用真实 PostgreSQL、Docker、workerd、管理 HTTP 接口与 Gateway 验证。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run TestWorkerReplicaScalingHTTP -v ./internal/workerpublish
```

用例把同一活动版本扩到两个真实 workerd 容器并确认 Gateway 向两个副本都分发请求。缩容时先让两个副本各持有流式请求，核对被移除副本的既有请求完成后容器才退出。容量不足返回 429，就绪检查失败返回 422，两种情况都保留原活动副本和路由并释放本次新增容量。多副本活动版本切换时，核对旧副本全部排空后删除，新版本只保留一个活动副本。部署与查询响应包含 `desired_replicas` 与 `replicas`，幂等重放返回原操作结果且不推进路由快照。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -v ./internal/workers
```

在 Docker Engine 29.5.2 的 `linux/arm64` 环境中，workerd `1.20261012.1` 执行 `POST /echo`，返回 HTTP 200、`X-Worker: workerd` 和响应正文 `POST /echo cloudlet`。无效兼容日期 `2099-01-01` 使进程以状态码 1 退出，并报告运行时支持的最晚日期 `2026-10-19`。入口用例验证了缺失文件、目录和越界路径的诊断。镜像内的 `linux/arm64` 二进制文件与 Cloudflare 发布文件解压后的 SHA256 一致。

同一入口中的 `TestWorkerdPersistsDurableObjectSQLite` 通过 HTTP 调用名为 `alpha` 和 `beta` 的两个对象。两个对象使用相同的 SQL 表和键保存各自的值。测试停止第一个容器，用原数据卷启动新容器，然后确认两个对象的标识和各自的值都保持不变。

`TestWorkerPreflightReportsRuntimePhase` 使用真实 workerd 分别载入可运行模块、语法错误模块和初始化报错模块，检查返回阶段为 `ready`、`load` 和 `initialize`。

## Worker 中断恢复验收

`TestWorkerDeploymentRecoveryAfterProcessTermination` 构建实际管理服务并启动真实 PostgreSQL、Docker、workerd 与 Gateway。用例在候选执行启动后终止管理进程，再用同一配置重启进程，覆盖候选接管、候选清理、已提交激活收尾和未提交激活重试。候选容器通过核对时，测试确认部署恢复为 `ready`，原操作进入成功终态，活动版本继续响应。候选容器缺失时，测试确认控制器清理执行、释放容量并把部署与操作记录为失败。已提交的激活在重启后完成旧容器排空与停止，尚未提交的激活在候选核对通过后完成切换。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -run '^TestWorkerDeploymentRecoveryAfterProcessTermination$' -v ./internal/workerpublish
```

## Worker 流式响应与断开验证

`TestWorkerPublicationHTTP` 通过管理 API 发布 `internal/workerpublish/testdata/streaming.mjs`，再使用真实 HTTP 连接访问 Gateway。完整请求收到 `first` 和 `last` 两段。取消请求在延迟的第二段之前收到第一段，随后终止客户端连接。测试在同一容器完成另一份等长流后读取容器日志，记录取消请求的实际处理。

手工验收时，使用项目所有者或开发者会话调用 [Worker 发布接口](workers.md#管理-api)。用测试模块作为 `module`，兼容日期设为 `2026-10-12`，域名设为 `streaming.localhost`。获取发布响应中的 `container_id`，按开发实例的 Gateway 端口运行以下命令。

```sh
curl --no-buffer -H 'Host: streaming.localhost' "$CLOUDLET_GATEWAY_URL/stream/full"
curl --no-buffer --max-time 3 -H 'Host: streaming.localhost' "$CLOUDLET_GATEWAY_URL/stream/abort"
docker logs "$CLOUDLET_WORKER_CONTAINER_ID"
```

完整请求会输出两行。限时请求先输出 `first`，再由 curl 以超时状态结束。用 workerd 日志核对 `cloudlet-stream:abort:first` 及后续处理，并访问域名根路径确认 Worker 仍可响应。本机 Docker Engine 29.5.2 和 workerd 1.20261012.1 的用例记录了 `cloudlet-stream:abort:completed`，表明客户端断开后，此 Worker 的延迟任务仍执行到了结束。

## Worker 构建验证

`runtimes/workers` 提供 TypeScript Worker 构建命令。默认入口为脚本目录下的 `src/index.ts`，默认输出为 `dist/index.mjs`。显式传入的相对路径按调用目录解释。`--entry` 必须属于 `--tsconfig` 的实际程序，未包含时终止构建。命令先执行 tsc 类型检查，再用 esbuild 打包为单文件 ES Module。

```sh
npm run check --workspace runtimes/workers
npm run build --workspace runtimes/workers
```

`TestWorkerBuildRunsInWorkerd` 使用同一示例源码构建两次并比较 SHA-256，再用固定 workerd 调用构建结果。`TestWorkerBuildReportsTypeErrors` 修改类型后验证构建返回 TS2322 诊断。

Node 测试验证不同调用目录的产物字节一致，配置外入口在写入产物前被拒绝，参数中的等号完整保留，未知参数和缺少参数值时终止构建。Workers CI 执行这些测试。

## Browser Run 验证

Browser Run 测试使用容器可以访问的本机 IPv4 地址。Linux 默认选择 Docker 网桥地址，macOS 选择一个本机非回环 IPv4 地址。WSL 或具有多个网络接口的开发机可以通过 `CLOUDLET_BROWSER_TEST_HOST` 指定监听的本机 IPv4 地址。临时测试页只应在受信任的开发网络运行。测试同时检查公开页可达，管理网桥、宿主回环和 Docker 宿主别名不可达。

在 Node.js 24 和本机 Linux Docker Engine 下执行：

```sh
npm --prefix runtimes/browser ci --ignore-scripts
npm --prefix runtimes/browser run check
docker build -t cloudlet-browser:check runtimes/browser
npm --prefix runtimes/browser run test:integration
```

集成测试自行构建镜像，启动非 root Chromium 容器，并使用测试进程提供的真实 HTTP 页面验证导航地址和标题。测试解码截图并检查 1280 × 720 的尺寸与页面像素，也覆盖无效凭据、没有可截图页面和超出 2 MiB 上限的结果。测试让 Chromium 等待未响应的页面或字体，分别验证导航和截图返回 504 并退出，并检查收到 SIGTERM 后正常退出。期限用例验证 RFC 3339 时间边界、纳秒格式下容器自行退出以及 Chromium 启动失败时保留实际错误。容器通过 `host-gateway` 访问测试页面，内部接口只发布至主机回环地址。Docker 主机需支持 Chromium sandbox 使用的用户命名空间。

运行 `go test -race -count=1 -tags=integration -run '^TestBrowserSessionCleanupHTTP$' -v ./internal/database` 核对管理 API 的会话回收。测试先打开页面，再在测试容器内终止 Chromium 主进程。Playwright 断开连接后运行时以退出码 1 终止，Docker 自动移除容器。会话到期前，目标仍为 `ready`，实际状态为 `failed`，再次导航返回 HTTP 409。关闭会话后核对项目和宿主机配额均已释放。

## 容器执行适配器验收

使用真实 Docker 启动 configs/images.json 中的固定镜像，读取适配器观测到的回环端口并请求预期响应。network 模式通过 `EnsureNetwork` 创建项目网络，核对容器没有发布主机端口，读取容器在该网络中的实际地址与稳定别名，并从同一网络的客户端容器通过 IP 与 DNS 名称分别发起真实 HTTP 请求。Docker Desktop 与 WSL2 中宿主机不能直接访问用户定义网络的容器地址，因此内部端点由同网络客户端验证。网络在创建与启动之间被删除时，启动返回 `ErrNetworkNotFound` 且容器保持 `created`；Docker 把网络 ID 前缀解析为其他网络时同样归类为 `ErrNetworkNotFound`。名称或归属标签不匹配的容器不会被启动、观测、停止或删除。停止和删除后容器、网络端点与端口释放。

项目网络验收为两个项目分别创建网络，核对确定性名称、bridge/local 形状和全部归属标签，并从同一项目的客户端通过 IP 与稳定别名访问服务。另一个项目的客户端访问相同端点失败。容器加入另一项目的网络、未管理网络或标签不匹配的网络时返回 `ErrNetworkNotOwned`，不会创建容器。同一项目已存在其他名称的管理网络时 `EnsureNetwork` 返回冲突。网络仍有运行或已停止容器时删除返回 `ErrNetworkInUse`，删除容器后删除成功并确认网络不存在，重复删除返回 `ErrNetworkNotFound`。

镜像准备使用真实 Docker Engine 和本地 registry。测试从空缓存按摘要拉取导入的测试镜像，核对返回的镜像标识与摘要；停止 registry 后再次准备，确认直接复用已核对摘要的本地镜像；再以不存在的摘要请求拉取，确认返回包含具体镜像引用的拉取失败。registry 镜像按 digest 固定，缺失时由 Docker Engine 拉取。

HTTP 就绪探测使用真实 Docker 启动延迟就绪、持续返回 503 和启动后退出的服务。延迟服务在探测期间连接失败，随后返回 200；持续 503 的服务在截止时间后返回 `ErrNotReady` 并保留最后状态；启动后退出的容器在截止时间前快速失败并报告退出码。未发布端口与不匹配归属分别返回明确错误；端口在探测期间暂时消失时，保留最近一次 HTTP 状态并继续报告端口缺失原因。单元测试还覆盖状态码已返回但响应体保持打开的流式服务，确认收到状态码后立即结束本次尝试，不等待响应体；100–199 的 1xx 状态码在访问 Docker 前被拒绝，避免配置后等待到超时。

```sh
make test-integration
# 只运行容器适配器
go test -race -count=1 -tags=integration ./internal/containers
# 只运行项目网络生命周期、隔离与归属限制
go test -race -count=1 -tags=integration -run TestAdapterProjectNetwork ./internal/containers
# 只运行内部网络端点
go test -race -count=1 -tags=integration -run TestAdapterNetworkAccess ./internal/containers
# 只运行启动时的网络缺失与网络 ID 前缀回归
go test -race -count=1 -tags=integration -run 'TestAdapterStartReportsMissingNetwork|TestAdapterCreateRejectsNetworkIDPrefix' ./internal/containers
# 只运行镜像准备
go test -race -count=1 -tags=integration -run TestAdapterPrepareImage ./internal/containers
# 只运行 HTTP 就绪探测
go test -race -count=1 -tags=integration -run TestAdapterWaitReady ./internal/containers
```

测试结束清理所属容器、本地 registry 与拉取的测试镜像。

## 容器配额验收

使用真实 Docker 和 configs/images.json 中的固定镜像，在受限容器内运行有限负载，核对 Docker 实际设置与触发结果。负载依赖固定镜像中的 busybox 工具（sh、timeout、head、tr、awk 与 ulimit），镜像工具集变化时需要同步调整。`containers.ProbeHostLimits` 读取 Docker Engine 报告的主机信息，按 CPU CFS 配额与周期、内存限制、PIDs 限制和 Linux nofile ulimit 报告宿主支持范围；不支持的项在验收中跳过并记录 Docker 给出的原因。

```sh
go test -race -count=1 -tags=integration -run 'TestProbeHostLimits|TestAdapterLimitsAcceptance' -v ./internal/containers
```

用例先用 docker inspect 核对创建时的 NanoCPUs、Memory、PidsLimit 与 nofile 软硬限制，再观察实际负载。内存负载的分配量超过 Docker 实际设置的 MemorySwap 上限；宿主没有限制内存交换（SwapLimit 为 false 或 MemorySwap 不大于 0）时，该用例跳过并记录原因：

| 限制 | 受限负载 | 预期触发结果 | 对照负载 |
| --- | --- | --- | --- |
| CPU | 500 毫核，忙循环约 2.5 秒 | CPU 用量低于单核满负荷，throttled_periods 大于 0 | — |
| 内存 | 64 MiB，分配并写入 200 MB | 容器被 OOM 终止，State.OOMKilled 为 true 或退出码为 137 | 1 GiB 时完成分配 |
| 进程 | 16 个 PIDs，循环创建 100 个进程 | 创建失败并以非零状态退出 | 128 个 PIDs 时创建 100 个进程成功 |
| 打开文件 | 64 个文件句柄，打开 200 个文件 | 打开失败并以非零状态退出，ulimit -n 为 64 | 1024 个句柄时打开 200 个文件成功 |

测试结束停止并删除容器，逐个确认容器不存在，再按本次验收的环境标签确认没有遗留容器。宿主支持范围随测试日志输出，实际结果按环境记录：

| 环境 | Docker Engine | cgroup | CPU | 内存 | PIDs | 打开文件 | 交换限制 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| WSL2 / Docker Desktop 4.99.0 | 29.9.3 linux/amd64 | v2 / cgroupfs | 支持 | 支持 | 支持 | 支持 | 支持 |

CI 的 Containers 任务在标准 Linux Docker 中执行同一用例；其他平台的结果需要单独记录。

## 执行模块的业务验收

以下为目标验收条件，随对应模块接入真实运行时完成。资源和状态依据 [平台设计](platform-design.md) 与 [执行环境设计](runtime-design.md)。

| 范围 | 必须观察的结果 |
| --- | --- |
| 资源权限 | 两个项目的用户访问、绑定、日志、产物和会话均受到项目权限限制 |
| 部署产物 | 实际上传包的摘要和运行内容一致，异常归档、路径和大小被拒绝，有效引用保护产物 |
| 版本激活 | 新版本通过预检与就绪检查后切换路由，预检失败保留原活动版本，过期激活请求返回冲突，已提交但未生效的快照在恢复后补齐 |
| 原生 Worker | 真实 workerd 执行声明的 HTTP、流、绑定与 WebSocket 行为，不支持的能力在部署时明确失败 |
| DO 连续性 | 同一对象跨 Worker 版本更新、Go 重启和运行时交接保持标识与数据，实际事务和并发符合声明 |
| 存储所有权 | 旧执行未确认结束时，新执行无法取得同一 DO 或独占数据卷的写入权 |
| 重启接管 | Go 重启后接管原执行实例、恢复路由，原容器可访问，未过期浏览器会话保留原页面并可重新连接 |
| 中断恢复 | 在资源创建、激活、交接和删除阶段实际终止控制器，重启后得到明确状态和可检查的恢复结果 |
| 配额与超时 | 验证实际 CPU、内存和并发限制，未知执行结果继续占用容量，超限和截止时间产生明确终态 |
| 浏览器生命周期 | 保留 Chromium sandbox，验证会话隔离、真实截图、后端不可用时的期限回收和完整退出后的容器释放 |
| 数据与产物清理 | 活动数据与历史版本按保留规则存在，删除确认后清理所属资源，其他项目的数据保持可用 |

隔离与资源限制按能力声明逐项验证，记录实际版本、平台、命令和结果。Docker 总配额与 Worker 级限制分别验收。跨 macOS、Linux、WSL2 的结果分别记录，已有的开发流程测试作为业务验收的基础。

## Browser Run 会话隔离验收

在启用 Docker 的 Linux 开发环境中运行：

```sh
go test -race -count=1 -tags=integration -run '^TestBrowserCookieAndDownloadIsolation$' -v ./internal/database
```

测试同时运行同项目的两个 Chromium 会话及另一个项目的一个会话。第一个会话登录本机测试站并下载文件，
其余两个会话仍显示访客页面，下载命令返回 422，且没有创建新的产物。尝试用其他会话标识或其他项目凭据读取已保存产物时均返回 404。
关闭第一个会话后，另外两个会话仍可导航。三个容器和预留全部释放后，原项目仍可通过正确的会话和产物标识下载已保存文件。

## 项目隔离验收

创建两个测试项目，各用不同的所有者会话。为每个项目发布一个真实 Docker 应用容器和一个带 Durable Object 的 Worker。使用相同的容器名、挂载目录和对象名，在两个项目分别写入不同值。

1. 通过管理 API 用项目 A 的会话读取项目 B 的容器和 Worker 部署，确认返回 404。对项目 A 的资源重复同样的异项目访问。
2. 通过 Docker 检查两个应用容器和两个 Worker 的项目网络归属。确认两个项目的私有应用入口相互隔离，各自已明确公开的 Gateway 域名可正常访问。
3. 检查两个应用的数据卷名称及归属标签，核对挂载目录内的值分别保存在各自的卷中。查询两个 Worker 的同名对象，核对对象标识和值互相独立。
4. 在各项目创建同名 Secret，分别读取自己的版本，确认异项目版本查询返回 404，部署与管理元数据不包含凭据明文。

升级验收使用 `TestLegacyWorkerTakeoverPreservesDurableStorage`。该测试先在 Docker 默认网桥上运行真实 Worker 并写入 Durable Object，再启动新控制器。旧域名应返回 404，旧执行和容量预留应释放。用新幂等键重新发布同名 Worker 后，应只加入所属项目网桥，并能通过原域名读取升级前写入的值。

在 PR 记录环境、执行步骤、HTTP 状态和可核对的结果。记录 Secret 版本标识即可。

## 任务协作

在已连接 Docker 的开发环境运行以下检查。完整集成流程也会执行这些测试。

```sh
go test -race -count=1 ./internal/workboard ./cmd/cloudlet ./internal/mcpserver
go test -race -count=1 -tags=integration -run '^TestWork(board|Review|Run)' ./internal/controlplane
go test -race -count=1 -tags=integration -run '^TestWork(Plan|CheckPage)' ./internal/controlplane
go test -race -count=1 -tags=integration -run '^Test(Executor|PersonalExecutorContact|ProjectRunSources|ReviewOwnerAccessChange)' ./internal/controlplane
go test -race -count=1 -tags=integration -run '^Test(TaskKnowledge|WorkEvaluation)' ./internal/controlplane ./internal/database
```

测试创建独立 PostgreSQL 数据库并执行迁移。通过实际管理服务验证并发编号、项目隔离、依赖环、检查项、评审送达、人工等待、标签、目标进度和归档。客户端测试编译 CLI 并连接真实 MCP 服务，跨两个账号核对同一任务的决策结果。

任务组测试使用 200 项任务和 2000 条依赖检查批量创建，用两个服务实例同时领取并核对并发上限。覆盖提交重放、已有任务的版本冲突和依赖环、暂停与停止、权限撤销、验收退回和通过后的结果交接。桌面和手机流程见 [工作台任务组测试](../tests/e2e/work-plans.spec.mjs)。

TestWorkPlanProjectQueue 先轮询空队列，再分派多组任务，检查普通任务、其他执行端和暂停的任务组各自保留工作。TestWorkCheckPage 切换站点版本后，使用登录会话核对原验收首页、项目隔离和浏览器沙箱。完整演示见[多个执行端交付构建报告](demo.md#多个执行端交付构建报告)。

TestTaskKnowledgeReferences 和 TestTaskKnowledgeClients 检查项目权限、陈旧版本、归档、执行期间的更改限制、移除后的领取结果和 CLI 与 MCP 的互通。TestTaskKnowledgeConcurrentWriters 验证所有者与开发者同时提交同一版本时只接受一次写入。TestWorkEvaluation 验证来源任务引用的知识不会进入任一评测组。

TestWorkRunHandoff 使用真实的 45 秒租约，两个客户端竞争一项任务，两个调度器核对失联状态。检查接手次数、旧凭据、重复提交、人工答复和验收记录。TestWorkRunWakeCancel 检查到期恢复和取消执行。TestWorkRunEvidence 使用实际进程的退出码和输出摘要检查验收失败后的任务状态。

TestPersonalExecutorContact 通过真实的领取与续约请求核对联系时间、排队数量与执行数量。停止联系并等待 45 秒后，服务保留最近联系的时间，标记为超时。TestExecutorClients 与 TestProjectRunSources 核对 CLI、MCP 和管理 API 的结果，检查分派人筛选、来源任务和不同账号之间的可见范围。

## 本地 Codex 执行端

常规测试中的 `TestRecordedContext` 回放长会话、连续工具调用、冲突记忆和大段活动正文，核对普通任务和评测的模型输入。批量生成命令、跨版本对比和实测结果见[上下文与 GC 压测](context-stress.md)。

用 `go test -race ./internal/agent ./pkg/client` 检查真实进程退出、摘要、超时、工作目录独占和连接地址。已登录 Codex 的本机可以运行下列测试，会调用真实模型。

```sh
go test -v -count=1 -tags=integration,codex -run '^TestCodexExecution$' ./internal/controlplane
go test -race -v -count=1 -tags=integration,codex -run '^TestCodexWatchQueue$' ./internal/controlplane
go test -race -v -count=1 -tags=integration,codex -run '^TestCodexPinnedKnowledge$' ./internal/controlplane
go test -race -v -timeout 20m -count=1 -tags=integration,codex -run '^TestCodexWorkPlan$' ./internal/controlplane
go test -race -v -count=1 -tags=integration,codex -run '^TestCodexPlanOnce$' ./internal/controlplane
```

测试创建独立的 Git 仓库与 PostgreSQL 项目。第一次执行请求用户选择版本文件名，检查答复前工作目录干净。提交答复后，第二个 CLI 进程接手任务。本地 cmp 核实文件内容与 git rev-parse HEAD 的完整输出一致。

TestCodexPinnedKnowledge 将随机文件名写入知识正文。任务引用该版本后，测试修改文件名并归档原条目。仅运行一轮 Codex，核对原文件名和提交编号，检查其他版本中的文件未生成。

TestCodexWorkPlan 使用单个常驻执行端启动两个并行的 Codex 进程，分别生成目录与静态资源的构建版本。分派人退回其中一项，核对补充文件后验收通过。下游在独立工作树合并两个分支，用 cmp 核实最终清单，用 git merge-base 核实两个已验收提交都在交付历史中。只有汇总任务发布站点。测试核对 Gateway 返回的首页摘要与本地提交内容。

TestCodexWatchQueue 使用同一个常驻 CLI 处理三项工作。第一项只读核对说明，独立的 cmp 因缺少版本文件返回非零。第二项的版本文件通过 cmp，预览首页只写入短编号，缺少要求的完整编号。第三项生成完整报告并发布到 revision 站点。测试核对两次失败的记录与领取顺序，检查只有合格的报告上传，并通过指定域名 review.localhost 的 Gateway 验收。随后以单次模式分别领取检查项未完成和验收域名冲突的任务，核对退出状态、站点版本、验收记录和文件归属。TestClaimPreservesAcceptanceAndCheckpoint 使用 51 条真实工具记录验证接手信息，并核对执行期间保留的人工确认。

## 成员认领与本机子 Agent

在已登录的本机 Codex 上执行以下测试。第一项使用真实 PostgreSQL 和两个账号验证认领、队列并发与源码权限。第二项使用 Codex 子 Agent 在独立工作树修改实际页面，主 Agent 审查并合并，检查消息、验收记录和源目录。

```sh
go test -race -count=1 -tags=integration -run '^Test(MemberCards|WorkspacePermissionsAndVersions)$' ./internal/controlplane
go test -race -v -timeout 10m -count=1 -tags=integration,codex -run '^TestCodexTeamDelivery$' ./internal/controlplane
```

在具备[隔离执行环境](agent-collaboration.md#linux-部署)的 Linux 主机上，同时提供 `CLOUDLET_TEST_AGENT_IMAGE` 和 `CLOUDLET_TEST_AGENT_NETWORK` 运行第二项。测试会使用实际的模型额度。

## 站点验收依据

执行 `go test -race -count=1 -tags=integration -run '^TestWorkAcceptance$' ./internal/database`。使用两个真实静态站点、PostgreSQL、Gateway 和管理 API，验证切换其中一个版本只影响对应任务，HTTP 200 但内容不符时拒绝完成，正确版本通过后仍可以读取历史记录。

## 工作台界面

使用构建后的 `web/dist` 测量首屏。打开浏览器网络面板并禁用缓存，分别用新会话访问未登录的首页、已登录的项目列表和任务详情链接。按脚本类型筛选请求，记录请求数、压缩响应大小和解压后的大小。登录前只查询会话，工作台脚本在登录成功后加载。打开连接执行端、验收和资源时检查各自的模块请求。

运行 `make web-check` 验证执行时间、工具事件分组和验收有效性，以及接口类型与前端构建。运行 `make test-e2e` 在桌面和手机尺寸下验证任务创建、检查项、分派与取消、收件箱答复、目标评审、知识来源、状态筛选、站点切换、证据过期及重新验收。浏览器使用实际管理 API、PostgreSQL 和 Gateway。

`go test -race -count=1 -tags=integration -run '^TestWork(ActivityFeed|WatchAcrossProjects|WatchedDecisions)$' ./internal/controlplane` 使用真实数据库、HTTP 和 MCP 验证跨任务活动、关注界限、翻页、事件重放、并发已读、答复和撤回，以及移除成员后的项目隔离。`tests/e2e/task-watch.spec.mjs` 用两个账号验证只读成员的关注、退订、待答复数量、未读提示和决策回顾。

`tests/e2e/task-trace.spec.mjs` 在桌面和手机尺寸下核对 106 条连续活动，并在 23 次执行中定位第 2 次的决策。轮询更新和切换页签之后，已加载的活动仍按事件编号倒序排列。

`tests/e2e/task-owner.spec.mjs` 验证按负责人和未分配筛选。`tests/e2e/executors.spec.mjs` 检查先分派再启动的连接说明与执行状态。`tests/e2e/task-session.spec.mjs` 检查在同一标签页重新登录、切换账号和撤销项目权限后的任务恢复。

## 定期复查

TestWorkReviewPlan 在真实 PostgreSQL 和 HTTP 上并发调度、重新创建调度器、等待决策并完成一轮任务。核对未解决请求期间无重复任务、过期目标版本返回 409、到期轮次保持唯一以及暂停后的计划状态。TestWorkReviewFailureAndAchievement 验证复查失败后不会重复分派，目标达成后停止计划并保留来源任务。工作台浏览器测试在桌面与手机上验证启用计划、答复决策、查看实际 HTTP 404 的失败原因、打开来源任务和停用计划。

## 任务资源

```sh
go test -race -count=1 -tags=integration -run '^TestTaskResourceCleanup$' ./internal/containerpublish
go test -race -count=1 -tags=integration -run '^Test(TaskResourceLedger|WorkAcceptance|StaticSiteVersionCleanup)$' ./internal/database
```

用真实容器验证临时执行释放、借用、移交、保留、失联超时、后续执行与重复回收。通过 Chromium 验证归还浏览器会话后的资源释放，通过独立 PostgreSQL 验证数据库绑定的保留，通过真实站点归档验证版本保留与清理。

## 纠正与对照评测

运行 `go test -race -count=1 -tags=integration -run '^TestWorkEvaluation$' ./internal/database`。实际写入两个独立文件，上传归档后再由管理服务读取。检查跨项目访问、来源追溯、错误起始摘要、其他任务的输出、缺少预期文本、重复报告、取消、未计分状态和历史文件保留。执行端提示词与单页文件限制由 `go test -race ./internal/agent ./internal/siteartifact` 验证。

真实模型调用按[现场演示](demo.md#检验一条纠正是否有用)执行。评测可以出现两组都通过、两组都失败或结果不同。判断平台是否正确的依据是下载文件的实际内容和各自的得分是否一致。
