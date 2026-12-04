# 第 4 课分析模型包

本文是软件工程课程设计第 4 课的分析模型说明，依据[需求规约](lesson-03-srs.md)与[追溯矩阵 v1](lesson-04-traceability.md)编写，关联任务 [#309](https://github.com/wendaining/cloudlet/issues/309)。模型源文件位于 [models/README.md](../../models/README.md)。

分析模型回答三个问题：系统里有什么对象，对象如何变化，对象之间如何协作。模型停在能够指导概要设计的深度，不展开数据库字段、接口签名与框架实现。

## 模型清单

| 视图 | 文件 | 课堂用途 |
| --- | --- | --- |
| 类图 | [class-model.mmd](../../models/class-model.mmd) | 看职责与关系 |
| Worker 版本状态图 | [state-worker-deployment.mmd](../../models/state-worker-deployment.mmd) | 看发布、激活与失败 |
| 容器执行状态图 | [state-container-execution.mmd](../../models/state-container-execution.mmd) | 看容量、启动、停止与恢复 |
| 浏览器会话状态图 | [state-browser-session.mmd](../../models/state-browser-session.mmd) | 看导航、截图、关闭与到期 |
| 操作记录状态图 | [state-operation.mmd](../../models/state-operation.mmd) | 看阶段推进与幂等 |
| 顺序图 | [models/README.md](../../models/README.md) 所列的 `seq-*.mmd` | 看 19 个用例的协作 |

## 课堂讲解路线

| 顺序 | 展示内容 | 讲解要点 | 时间 |
| --- | --- | --- | --- |
| 1 | 类图全貌 | 先指项目、Worker、容器、浏览器会话四个核心对象，再指 Operation 与 Route 两条横切线。说明类名、职责、关系与多重性。 | 4 分钟 |
| 2 | Worker 版本状态图 | 从候选版本 B 讲到激活，重点停在预检失败、就绪失败与控制器恢复三个分支。 | 3 分钟 |
| 3 | 容器执行状态图 | 从容量预留讲到运行，再讲停止、清理待确认、取消与异常退出恢复。 | 3 分钟 |
| 4 | 三条顺序图 | 只讲 Worker 发布、容器启动、浏览器会话三条主链，其余顺序图按老师提问跳转。 | 4 分钟 |
| 5 | 追溯矩阵 | 任选一条需求，从需求 ID 查到用例、模型元素与调研依据，证明闭环。 | 2 分钟 |

## 类模型

类图包含 23 个分析类，按六组职责阅读。逐类职责见类图，需求与类的对应关系见追溯矩阵 v1。

| 分组 | 关键类 | 职责 |
| --- | --- | --- |
| 授权 | `User`、`Session`、`Project`、`ProjectMember`、`ProjectQuota` | 登录、项目边界、角色与配额 |
| 发布 | `Worker`、`Deployment`、`Artifact`、`SecretVersion` | 不可变版本、产物与绑定 |
| 执行 | `DurableNamespace`、`DurableObject`、`Container`、`ContainerConfig`、`Volume`、`Execution` | DO 状态、容器配置、数据卷与实际执行 |
| 访问 | `BrowserSession`、`BrowserPage`、`Route`、`Gateway` | 浏览器页面、域名路由与请求转发 |
| 操作 | `Operation`、`CapacityReservation` | 幂等操作、阶段推进与容量预留 |
| 通知 | `WebhookSubscription`、`WebhookEvent` | 失败事件、签名与投递结果 |

关系重点看三处：`Project` 拥有各类资源，`Execution` 同时服务容器与浏览器会话，`Operation` 贯穿发布、启动、停止与通知。

## 状态模型

| 状态图 | 课堂看什么 | 异常路径 |
| --- | --- | --- |
| Worker 版本 | 候选版本 B 如何变成活动版本 | 预检失败、就绪失败、激活冲突与控制器恢复，失败时保留版本 A |
| 容器执行 | 容量预留、启动、就绪、运行与停止 | 容量不足、就绪失败、取消、清理失败与恢复预算耗尽 |
| 浏览器会话 | 创建、导航、截图与关闭 | 容量不足、导航超时、到达期限与清理失败 |
| 操作记录 | 阶段推进与终态 | 输入、权限、预检、就绪与激活失败，相同幂等键返回原结果 |

DO 命名空间交接（NFR-04）当前由类图中的 `DurableNamespace` 表达，未展开为独立状态图。容器执行的取消路径来自实现层 #122，SRS v1.0 没有取消需求，因此不计入 24 条需求的追溯。

## 顺序模型

课堂只展开三条主链，其余顺序图按提问跳转。

| 主链 | 顺序图 | 讲解重点 |
| --- | --- | --- |
| Worker 发布 | [seq-uc04-worker-publish](../../models/seq-uc04-worker-publish.mmd) | 保存产物、预留容量、启动 workerd、就绪后注册路由 |
| 容器启动 | [seq-uc10-container-start](../../models/seq-uc10-container-start.mmd) | 校验摘要与挂载、预留容量、启动 Docker、HTTP 就绪 |
| 浏览器会话 | [seq-uc13-browser-session](../../models/seq-uc13-browser-session.mmd) | 预留容量、启动 Chromium、导航并返回地址与标题 |

另外 16 张顺序图分别对应 UC-01、UC-02、UC-03、UC-05、UC-06、UC-07、UC-08、UC-09、UC-11、UC-12、UC-14、UC-15、UC-16、UC-17、UC-23、UC-24，文件与用例的对应关系见[追溯矩阵 v1](lesson-04-traceability.md)。

## 追溯与自查

追溯链从调研证据 F1 至 F6 开始，经过用户故事 Issue #31 至 #54，到需求 ID、用例编号和模型元素。24 条需求全部有模型元素。

| 检查问题 | 结论 |
| --- | --- |
| 类图覆盖所有用例吗 | 23 个类覆盖成员角色与全部资源对象 |
| 状态图遗漏异常路径吗 | 四张状态图覆盖失败、取消、清理与恢复 |
| 顺序图与用例对应吗 | 19 张顺序图每张只对应一个用例 |
| 模型是否过细 | 不记录数据库字段、实现签名与框架类型 |

## 评审问题

| 问题 | 当前依据 |
| --- | --- |
| 分析类数量与粒度是否合适 | 23 个类覆盖六组职责，未引入框架类型 |
| 状态划分是否符合预期 | Worker 版本与容器执行分别区分候选、活动、失败、排空与恢复 |
| 追溯矩阵是否足够具体 | 每条需求列出类名、状态图或顺序图，模型文件可以反查需求 |

SRS v1.0 发布材料见 [SRS v1.0 发布说明](srs-v1.0-release.md)。
