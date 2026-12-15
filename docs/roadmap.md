# 产品范围与验证依据

## 用户需要解决的问题

小团队让 Agent 处理一项需要多次交接的工作。执行者需要找到下一步和已经作出的决定。负责人需要知道工作停在哪里。验收人需要独立查看交付物，确认上一次的结论是否仍然有效。

Cloudlet 以项目内的一项任务为记录单位。任务可以跨越多次执行，工作目录由本地执行端持有。目标可以包含多项任务，成员根据实际结果决定目标是否达成。

现有实现支持把一次中断、一次人工答复和一份可复查的交付物串在一起。[现场演示](demo.md)给出实际运行记录和复验步骤。团队是否愿意持续使用，仍需要在真实项目中观察。

## 交付范围

| 增量 | 用户能完成的工作 | 交付判断 |
| --- | --- | --- |
| 任务交接 | 指定负责人，登记依赖、检查项和下一步，收件人答复阻塞请求 | 第二个账号能在自己的收件箱找到问题，答复后任务按依赖状态恢复 |
| 持续执行 | 分派给可信的本地执行端，异常中断后由新进程领取，按计划复查长期目标 | 同一项工作只有一个有效执行权。旧凭据无法补交新的结果 |
| 独立验收 | 运行验收程序，发布并核对单页，记录文件归属，复验历史结论 | 实际响应与指定条件不符时不能完成。切换版本后能找到受影响的任务 |
| 复用纠正 | 选择一个起始版本和一条纠正，比较两次执行的输出 | 原始组和纠正组共用输入摘要。打开任意一组能检查其独立轨迹与输出 |
| 复用知识 | 选定一份经过确认的说明，交给下一项任务使用 | 知识条目更新或归档后，仍能查到执行端收到的原文和版本 |
| 理解版本变化 | 对照功能阶段、Git 提交与隔离验证记录 | 选择一个阶段能看到相关版本，选中提交能查到差异基准、命令和实际结果 |

项目采用既有的成员权限。所有者管理成员、登记资源和建立对照评测。开发者维护任务、目标和知识。查看者能读取本项目记录并回答发给自己的请求。分派使用当前负责人的身份，执行端按账号、项目和名称领取。

## 需求与实现

以下编号对应 GitHub Issue。代码与测试链接指向本仓库文件。每次验证使用当前检出的版本，已运行结果见[现场记录](demo.md#一次实际运行)。

| 需验证的行为 | Issue 和 PR | 实现 | 检查 |
| --- | --- | --- | --- |
| 依赖、处理请求、目标与知识来源 | #339，#337 | [任务与请求](../internal/workboard/tasks.go) | [TestWorkboard](../internal/controlplane/workboard_integration_test.go) |
| 关注任务、查看未读更新并追溯已处理的请求 | #373，#360 | [活动和关注](../internal/workboard/feed.go) | [跨项目与分页](../internal/controlplane/work_feed_integration_test.go) |
| 在下一项任务中使用确认过的知识版本 | #371，#360 | [知识引用](../internal/workboard/task_knowledge.go) | [TestCodexPinnedKnowledge](../internal/controlplane/knowledge_live_test.go) |
| 退出后并发请求无法恢复旧会话 | #344，#346 | [会话管理](../internal/controlplane/sessions.go) | [TestLogoutDuringProjectRead](../internal/controlplane/session_concurrency_integration_test.go) |
| 并发领取、续约、失联接手、重复事件 | #341，#343 | [领取](../internal/workboard/runs.go)、[调度](../internal/workboard/scheduler.go) | [TestWorkRunHandoff](../internal/controlplane/work_runs_integration_test.go) |
| 从本地执行、请求决定、验收文件 | #342，#347 | [执行端](../internal/agent/runner.go) | [TestCodexExecution](../internal/controlplane/codex_live_test.go) |
| 区分有任务排队、最近联系和联系超时 | #377，#360 | [执行端记录](../internal/workboard/executors.go) | [权限、续约和真实超时](../internal/controlplane/work_executors_integration_test.go) |
| 单项验收失败后继续领取独立任务 | #367，#374 | [验收过程](../internal/agent/runner.go) | [TestCodexWatchQueue](../internal/controlplane/watch_queue_live_test.go) |
| 任务条件或发布版本变化后提示重验 | #262，#349 | [验收](../internal/workboard/checks.go) | [TestWorkAcceptance](../internal/database/work_acceptance_integration_test.go) |
| 发布通过本地校验的单页并关联交付物 | #348，#350 | [发布](../internal/agent/preview.go) | [TestPreviewBoundary](../internal/agent/preview_test.go) 与现场发布 |
| 在桌面和手机中交接同一项任务 | #345，#352 | [工作台](../web/src/work/Board.tsx) | [Chromium 流程](../tests/e2e/workboard.spec.mjs) |
| 重新登录和翻页后仍能找到来源任务与早期执行 | #345，#360 | [任务详情](../web/src/work/TaskPanel.tsx) | [重新登录](../tests/e2e/task-session.spec.mjs)、[执行定位](../tests/e2e/task-trace.spec.mjs) |
| 到期复查，未结任务不重复分派 | #351，#353 | [复查调度](../internal/workboard/goal_schedule.go) | [TestWorkReviewPlan](../internal/controlplane/work_schedule_integration_test.go) |
| 原负责人失去写入权限时停止复查和在途执行 | #368，#376 | [成员权限变更](../internal/database/project_members.go) | [TestReviewOwnerAccessChange](../internal/controlplane/member_schedule_integration_test.go) |
| 借用、移交与回收临时执行 | #257，#354 | [资源归属](../internal/workboard/resources.go) | [TestTaskResourceCleanup](../internal/containerpublish/task_resources_integration_test.go) |
| 用同一起始文件验证历史纠正 | #259，#355 | [对照执行](../internal/agent/evaluate.go)、[结果判定](../internal/workboard/evaluations.go) | [TestWorkEvaluation](../internal/database/evaluation_integration_test.go) |
| 从 Git 历史提取功能阶段，验证并清理选定提交 | #306，#308 | [演化分析](../internal/evolution/service.go) | [MCP 与权限](../internal/evolution/service_integration_test.go)、[双轨图](../tests/e2e/evolution.spec.mjs) |

### 交付环境

| 需验证的行为 | Issue 和 PR | 实现 | 检查 |
| --- | --- | --- | --- |
| 从镜像启动服务，核对端口、路由、退出和释放 | #2，#362 | [容器发布](../internal/containerpublish/service.go) | [TestContainerPublicationHTTP](../internal/containerpublish/service_integration_test.go) |
| 用 Docker 时钟确定日志时间窗口 | #372，#375 | [日志查询](../internal/containerpublish/logs.go) | [TestContainerFollowLogsHTTP](../internal/containerpublish/follow_logs_integration_test.go) |
| 发布 Worker，停止指定部署并释放路由和副本 | #3，#363 | [停止部署](../internal/workerpublish/stop.go) | [发布](../internal/workerpublish/service_integration_test.go)、[多副本](../internal/workerpublish/scale_integration_test.go) |
| 并发更新、对象隔离、重启与持久化 | #39，#356，#4，#364 | [计数 Worker](../internal/workerpublish/testdata/counter.mjs) | [TestDurableObjectConcurrentUpdates](../internal/workerpublish/counter_integration_test.go) |
| 会话结束、到期或 Chromium 意外退出时核对容量 | #5，#361 | [会话清理](../internal/browser/cleanup.go) | [关闭与到期](../internal/database/browser_cleanup_integration_test.go)、[实际进程退出](../internal/database/browser_exit_integration_test.go) |
| 重启后按项目权限读取元数据和副本状态 | #6，#365 | [项目资源](../internal/controlplane/resources.go) | [TestProjectResourcesQuery](../internal/controlplane/resources_integration_test.go) |
| 核对容器、Worker 的目标状态和实际执行 | #54，#366，#144，#369，#145，#370 | [资源列表](../web/src/resources/ResourceList.tsx) | [真实容器和 Worker](../tests/e2e/resources.spec.mjs)、[控制器重启](../internal/workerpublish/controller_coexistence_integration_test.go) |

## 使用边界

执行端能否在另一台机器上继续，取决于它能否访问相同代码和文件。Cloudlet 持久化进度、答复和登记过的产物，未提交的本地更改仍在原机器上。对外部系统的写入需要由调用方提供幂等控制。工作台可以显示一次交接的证据，无法保证任意外部调用只执行一次。

本地程序适合验证编译、测试或文件内容。单页验收检查真实 HTTP 响应中的文本。视觉呈现、交互正确性和开放式质量需要用浏览器或由人复查。执行端需要可信工作目录和有效的登录会话。模型调用、网络、存储、会话期限都可能中断工作。

已有的 Workers、容器、静态站点、浏览器会话和数据库绑定用于运行交付物或收集证据。当前自动发布限定为单个 HTML 文件。对通用应用托管、集群管理和自动扩缩容不作交付承诺。

## 下一步如何验证需求

请两位实际合作过的成员各挑一项跨天任务。让接手人仅使用项目提供的记录，独立说出上次中断的位置、已确认的选择、当前交付版本和下一步。记录找到这四项事实所需时间、重复询问次数、验收漏报以及维护记录花费的时间。用一项复杂度相近、沿用原有协作方式的任务做比较。

若两种方式都能很快完成交接，或维护记录的成本高于节省的时间，就应当缩小适用场景。若成员反复需要回到聊天记录确认决策，先修正缺失的记录。访谈与观察由实际参与者确认后，再决定要扩展的能力。

## 课程基线

原[需求规约](course/lesson-03-srs.md)、[分析模型](course/lesson-04-analysis-models.md)和[追溯矩阵](course/lesson-04-traceability.md)保留 srs-v1.0 的交付范围。当前工作台方向作为后续需求变更提出。原有资源执行能力继续提供可验证的交付环境。课程基线的变更审查、真人访谈与最终批准需要单独记录。
