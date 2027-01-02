# Cloudlet 测试报告

本次检查沿 Taskboard 的构建报告流程验证任务分派、中断接手和交付验收，同时复验[两个 Worker 里程碑](lesson-07-design.md#迭代计划)。测试点对应[需求与实现](traceability.md)和[后续变更](reviews.md)。

## 双机协作验收

2027 年 1 月 2 日在隔离实例验证 [Issue #423](https://github.com/wendaining/cloudlet/issues/423)。Mac 与 Linux 执行端从同一初始提交 `86ce251a` 开始。两个执行端在 13:40:10 和 13:40:11 领取任务。验收过程见[双机投票页演示](../agent-collaboration.md)。

| 检查 | 结果 |
| --- | --- |
| 两台机器交付 | Mac 提交 `1f9d07d2`。Linux 使用 Docker、gVisor 和经 Magpie 接入的 DeepSeek，子 Agent 在独立工作树修改页面，主 Agent 审查后合入任务分支。 |
| 执行连续性 | 13:55:05 停止 Mac 执行端。在独立的手机尺寸浏览器中退回 Linux 的任务。13:56:10 领取，13:56:55 完成。新提交 `30f1a456` 在集合时间旁增加雨天安排，父提交为 `9186d0d5`。 |
| 线上交互 | 在隔离实例手动投票，票数从 0 增至 1。Browser Run 在旧版修订前和两份最终方案上分别投票，共计 4 票。每次重新打开页面后核对票数和截图摘要。 |
| 历史权限 | 可以打开原版的只读预览。对已被替换的页面发出投票请求，服务返回 HTTP 409。独立账号读取未授权的源码返回 HTTP 404。 |

初稿生成和修改时间受模型影响。首次演练中，Mac 的第一轮达到 12 分钟时限。重新领取后，执行端在原目录继续，保留文件，交付结果有独立的执行编号。这里测试的是执行端离线，Mac 操作系统仍在运行。

## 环境与范围

| 项目 | 本次环境 |
| --- | --- |
| 代码 | [8dd80ed](https://github.com/wendaining/cloudlet/commit/8dd80edcbd6ffeabcff74e8c56fed0463605b474)，[对应 CI](https://github.com/wendaining/cloudlet/actions/runs/52539790615) 成功 |
| 主机 | macOS arm64，Go 1.27.5，Node.js 26.15.1，Docker Engine 29.5.2，Colima 虚拟机配置 4 核、6 GiB |
| 服务 | PostgreSQL 18.7，workerd 1.20261012.1，Go 管理 API 和 Gateway |
| 交互 | Chromium 访问构建后的工作台。两个本地程序使用管理 API 领取任务，读取 Git、Go 和前端依赖，调用[独立验收程序](../../scripts/verify-build-report.mjs)。浏览器自动化提交选择与审批。 |

本次浏览器演示使用项目副本，报告中的 Git 编号标识输入版本。使用 Codex、隔离工作树和提交交接的实测结果另见 [PR #416](https://github.com/wendaining/cloudlet/pull/416)。按[现场演示步骤](../demo.md#多个执行端交付构建报告)可运行该流程。

## Taskboard 验收结果

| 验收场景 | 本次观察 | 复验入口 |
| --- | --- | --- |
| 批量创建和依赖 | 6 项任务、5 条依赖。3 项版本核对完成后才能汇总清单。标题与清单都确认后才发布，最终完成 6 项。 | [任务组示例](../build-report.json)、[浏览器测试](../../tests/e2e/work-plans.spec.mjs) |
| 失联与接手 | 后端核对执行端写入检查点后终止。两轮开始时间相隔 46.81 秒。首轮为 interrupted，下一轮为 succeeded，旧凭据续约返回 HTTP 409。 | [TestWorkRunHandoff](../../internal/controlplane/work_runs_integration_test.go) |
| 输入变更与人工验收 | 原清单等待验收时重新打开前置任务。即使前置任务再次完成，批准原清单仍返回 409。退回后新一轮可读取更新后的前置结果。 | [TestWorkPlanDependencyHandoff](../../internal/controlplane/work_plan_http_integration_test.go) |
| 交付与重验 | 报告首页返回 HTTP 200，包含完整的源代码提交编号。预览页面与 Gateway 响应的 SHA-256 相同，重验得到同一响应摘要。 | [TestWorkCheckPage](../../internal/controlplane/work_check_page_integration_test.go)、[TestWorkAcceptance](../../internal/database/work_acceptance_integration_test.go) |
| 任务组规模上限 | 一次保存 200 项任务和 2000 条依赖，用时 1.278 秒。数据库分别登记 200 条任务组成员记录、2000 条依赖和 200 条排队记录。 | [TestWorkPlanBatch](../../internal/controlplane/work_plans_integration_test.go) |
| 创建失败与权限收回 | 组内输入无效时整个事务回滚。分派人失去写入权限后，任务组停止并收回执行权。 | [TestWorkPlanRollback、TestWorkPlanRevocation](../../internal/controlplane/work_plans_integration_test.go) |

46.81 秒取自同一项任务的两次开始时间。租约为 45 秒，调度检查与执行端轮询也需要时间。1.278 秒是一次本地创建操作的用时。两项数据都只描述本次观察。

## 运行环境与非功能验证

| 验收项 | 本次观察 |
| --- | --- |
| 里程碑一，首次发布 | 创建返回 201 和 Location。域名返回 A，模块与版本记录摘要一致。Docker 限制为 1 核、256 MiB、128 个进程和 1024 个文件句柄。无效模块返回 422，申请超过两个实例的项目配额返回 429。 |
| 项目权限，NFR-01 的管理接口 | 对同一版本查询地址，项目所有者得到 200，另一项目的所有者得到 404。公开访问仍返回 A。 |
| 里程碑二，切换与恢复 | B 就绪时域名仍返回 A。显式激活后返回 B，重复激活返回同一操作编号。候选 C 初始化失败返回 422，B 继续服务。恢复 A 时产生新的部署编号，模块摘要与历史版本一致。 |
| 扩缩容与停止 | 扩容后连续 6 次请求在两个实例间交替。缩容后仅保留一个容器和一份预留。先停止候选版本再停止活动版本，域名返回 404，容器与有效预留数均为 0。 |
| 发布中断恢复，NFR-02 | 候选容器运行且尚未就绪时终止 Go 控制器。重启后容器标识不变，候选状态为 ready，操作为 succeeded，原版本仍能响应。另有集成测试验证候选容器缺失时的清理。 |
| 对象状态 | 64 个并发请求全部成功，返回 64 个不同的递增值，最终计数为 64。另一个对象和另一项目的计数均保留为 1。恢复中断的停止操作后，原对象再次递增到 65。 |

[性能验收条件](lesson-03-srs.md#非功能需求)指定 4 核、4 GiB、20 路并发和 60 秒持续请求。本次完成容量准入和对象并发检查，未测量该条件下的第 95 百分位响应时间与成功率。

## 复验命令

在[开发环境](../development.md)准备好 Docker 与 Go 后，从仓库根目录执行。以下命令均通过。测试使用真实 PostgreSQL、HTTP 服务和相应运行时，`-count=1` 禁用测试结果缓存。

```sh
export DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}' colima)"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
go test -race -count=1 -tags=integration -timeout=10m -v -run '^(TestWorkPlan(HTTP|Clients|ProjectQueue|Candidates|DependencyHandoff|Review|Admission|Rollback|Revocation|Batch)|TestWorkRunHandoff|TestWorkAcceptance)$' ./internal/controlplane ./internal/database
go test -count=1 -race -tags=integration -v -run '^(TestWorkCheckPage|TestWorkRunEvidence|TestPostgresMigrationAccountsSessionsAndProjects)$' ./internal/controlplane ./internal/database
go test -count=1 -race -tags=integration -v -run '^(TestWorkerPublicationHTTP|TestWorkerDeploymentRestoreHTTP|TestWorkerReplicaScalingHTTP|TestWorkerDeploymentRecoveryAfterProcessTermination|TestDurableObjectConcurrentUpdates)$' ./internal/workerpublish
go test -race -count=1 -tags=integration -run '^TestCapacityReservation$' -v ./internal/capacity
go test -count=1 -race -tags=integration -run '^TestContainerFollowLogsHTTP$' -v ./internal/containerpublish
```

前两行指定本次使用的 Colima Docker 环境。其他主机按[测试说明](../testing.md)设置 Docker 地址。运行时镜像需提前下载，首次下载时间取决于网络。
