# 第 4 课分析模型包

本文是软件工程课程设计第 4 课的分析模型说明，依据[需求规约](lesson-03-srs.md)与[追溯矩阵 v1](lesson-04-traceability.md)编写，关联任务 [#309](https://github.com/wendaining/cloudlet/issues/309)。模型源文件位于 [models/README.md](../../models/README.md)。

分析模型回答系统里有什么对象、对象如何变化、对象之间如何协作。模型停在能够指导概要设计的深度，不展开数据库字段、接口签名与框架实现。

## 模型清单

| 视图 | 文件 | 作用 |
| --- | --- | --- |
| 类图 | [class-model.mmd](../../models/class-model.mmd) | 识别分析类、职责、属性与关系 |
| Worker 版本状态图 | [state-worker-deployment.mmd](../../models/state-worker-deployment.mmd) | 描述部署从接收到激活、失败与恢复的过程 |
| 容器执行状态图 | [state-container-execution.mmd](../../models/state-container-execution.mmd) | 描述容量预留、启动、就绪、停止、取消与异常退出恢复 |
| 浏览器会话状态图 | [state-browser-session.mmd](../../models/state-browser-session.mmd) | 描述会话创建、导航、截图、关闭与到期回收 |
| 操作记录状态图 | [state-operation.mmd](../../models/state-operation.mmd) | 描述操作阶段推进、成功、失败与幂等重放 |
| 顺序图 | [models/README.md](../../models/README.md) 所列的 `seq-*.mmd` | 描述 19 个核心用例的参与者、消息顺序与结果 |

## 类模型

类图包含 23 个分析类。每个类都能通过用例追溯到需求条目，职责按项目授权、发布、执行、访问、操作与通知六组划分。

| 类 | 职责 | 主要关系 | 相关用例 |
| --- | --- | --- | --- |
| `User` | 保存账号身份与启用状态 | 建立多个 `Session`，参与多个 `ProjectMember` | UC-01、UC-02 |
| `Session` | 保存登录会话与期限 | 属于一个 `User` | UC-01 |
| `Project` | 资源与权限边界 | 拥有成员、Worker、容器、浏览器会话、操作、路由、配额、容量预留、Webhook 订阅与凭据版本 | UC-02、UC-03、UC-18 |
| `ProjectMember` | 记录项目角色与权限判断 | 关联一个 `User` 与一个 `Project` | UC-02、UC-03、UC-17 |
| `ProjectQuota` | 保存项目 CPU、内存与实例额度 | 属于一个 `Project` | UC-22 |
| `Worker` | 稳定应用身份与活动版本 | 拥有多个 `Deployment` 与 `DurableNamespace` | UC-04、UC-05、UC-06 |
| `Deployment` | 不可变代码版本与绑定 | 引用 `Artifact` 与固定 `SecretVersion` | UC-04、UC-05、UC-06、UC-19、UC-21 |
| `Artifact` | 按 SHA-256 保存不可变内容 | 被 `Deployment` 与 `BrowserSession` 引用 | UC-04、UC-14 |
| `DurableNamespace` | DO 稳定命名空间与执行所有权 | 拥有多个 `DurableObject` | UC-08、UC-09、UC-21 |
| `DurableObject` | 保存对象状态与事务 | 属于一个 `DurableNamespace` | UC-08、UC-09 |
| `Container` | 容器逻辑资源与活动配置 | 拥有配置版本、执行与数据卷 | UC-10、UC-11、UC-12、UC-20 |
| `ContainerConfig` | 不可变镜像、端口、资源与挂载配置 | 挂载一个或多个 `Volume` | UC-10、UC-11 |
| `Volume` | 持久化数据卷与写者归属 | 最多关联一个写入执行 | UC-11、UC-18 |
| `Execution` | 一次实际执行与观测结果 | 占用容量预留，服务容器或浏览器会话 | UC-10、UC-12、UC-15、UC-19、UC-20 |
| `BrowserSession` | 有期限的浏览器会话 | 运行于一个 `Execution`，打开多个页面并产出产物 | UC-13、UC-14、UC-15 |
| `BrowserPage` | 会话内的页面标识、地址与标题 | 属于一个 `BrowserSession` | UC-13 |
| `SecretVersion` | 加密凭据的独立版本 | 属于一个 `Project`，被 `Deployment` 固定引用 | UC-18 |
| `Operation` | 幂等操作、阶段与终态 | 属于一个 `Project`，观测执行并触发 Webhook 事件 | UC-03、UC-16、UC-17、UC-19、UC-23、UC-24 |
| `Route` | 域名、路径前缀与上游 | 属于一个 `Project`，由 `Gateway` 加载 | UC-07、UC-20 |
| `Gateway` | 按快照转发公开请求 | 读取 `Route` 快照 | UC-07、UC-20 |
| `CapacityReservation` | 主机与项目容量预留 | 关联一个 `Execution` | UC-10、UC-22 |
| `WebhookSubscription` | 保存启用端点与签名密钥标识 | 属于一个 `Project` | UC-23 |
| `WebhookEvent` | 保存事件标识、签名与投递结果 | 由失败操作触发 | UC-23 |

## 状态模型

状态图使用状态、事件、守卫条件与动作四个要素。每个状态都有进入路径，除终态外都有离开路径。异常路径与恢复路径单独标出。

| 状态图 | 关键状态 | 关键事件与守卫 | 异常路径 |
| --- | --- | --- | --- |
| Worker 版本 | 已接收、已保存、预检中、准备执行、候选就绪、激活中、活动版本、排空中、已停止、失败、恢复核对 | 预检通过才能准备执行，发布序号匹配才能激活，快照生效才算成功 | 模块或绑定不兼容进入失败，就绪超时进入失败，控制器重启进入恢复核对，失败版本保留原活动版本 |
| 容器执行 | 已登记、容量已预留、启动中、就绪探测、运行中、停止中、清理待确认、已停止、已拒绝、已取消、失败、恢复核对、异常退出处理、观测缺失 | 容量预留成功才能启动，HTTP 就绪且路由生效才能运行，单写者约束保护可写数据卷 | 容量不足进入已拒绝，就绪失败进入失败，取消未就绪启动进入已取消，异常退出按预算创建新执行，清理失败保留容量 |
| 浏览器会话 | 已登记、启动中、可用、导航中、截图中、关闭中、清理待确认、已关闭、已拒绝、失败 | 容量与宿主能力满足才能启动，Chromium 就绪才能导航，页面可截图才能产出产物 | 容量不足进入已拒绝，导航超时进入失败，到达期限进入关闭，清理失败保留容量 |
| 操作记录 | 已接收、已保存、已预检、已准备、已激活、成功、失败 | 阶段按顺序推进，调用方提供预期阶段才能推进，相同幂等键返回原结果 | 输入、权限、幂等键冲突、预检、就绪、激活或快照失败均进入失败，确定失败且清理完成后释放容量 |

DO 命名空间交接（NFR-04）当前由类图中的 `DurableNamespace` 表达，未展开为独立状态图，行为层模型留待后续补充。

容器执行的取消路径（`cancelled`）对应实现层 #122，SRS v1.0 没有取消需求，因此不计入 24 条需求的追溯；保留该状态用于反映真实生命周期。

## 顺序模型

每张顺序图对应一个用例，图中标出参与者、消息顺序、关键返回结果与失败分支。

| 顺序图 | 用例 | 关键结果 |
| --- | --- | --- |
| [seq-uc01-login](../../models/seq-uc01-login.mmd) | UC-01 | 正确凭据建立 HttpOnly 会话，刷新后恢复账号与项目权限，错误密码返回 401 |
| [seq-uc02-members](../../models/seq-uc02-members.mmd) | UC-02 | 所有者保存成员角色，开发者越权返回 403，非成员返回 404 |
| [seq-uc03-resource-status](../../models/seq-uc03-resource-status.mmd) | UC-03 | 成员读取目标状态、实际状态与最近操作，跨项目查询返回 404 |
| [seq-uc04-worker-publish](../../models/seq-uc04-worker-publish.mmd) | UC-04 | 保存不可变版本，启动真实 workerd，就绪后注册路由并返回 Worker 响应 |
| [seq-uc05-worker-activate](../../models/seq-uc05-worker-activate.mmd) | UC-05 | 版本 B 就绪后切换流量，域名保持不变，重复激活返回原结果 |
| [seq-uc06-worker-failure](../../models/seq-uc06-worker-failure.mmd) | UC-06 | 预检或就绪失败记录原因，原活动版本继续处理公开请求 |
| [seq-uc07-gateway-route](../../models/seq-uc07-gateway-route.mmd) | UC-07 | 已知域名转发，未知域名返回 404，上游不可达返回 502 |
| [seq-uc08-durable-object](../../models/seq-uc08-durable-object.mmd) | UC-08 | 同一对象标识读取已提交值，未提交事务不可见，不同对象不共享状态 |
| [seq-uc09-durable-object-concurrency](../../models/seq-uc09-durable-object-concurrency.mmd) | UC-09 | 并发增量串行提交，最终计数等于成功请求数，其他对象与项目状态不变 |
| [seq-uc10-container-start](../../models/seq-uc10-container-start.mmd) | UC-10 | 容量准入后启动真实容器，HTTP 就绪后注册路由并返回容器响应 |
| [seq-uc11-container-volume](../../models/seq-uc11-container-volume.mmd) | UC-11 | 写入数据卷后停止并再次启动，新执行读取原数据，单写者冲突返回 409 |
| [seq-uc12-container-stop](../../models/seq-uc12-container-stop.mmd) | UC-12 | 先撤销路由再停止容器，确认清理后释放容量，删除时移除声明的数据卷 |
| [seq-uc13-browser-session](../../models/seq-uc13-browser-session.mmd) | UC-13 | 容量准入后启动 Chromium，导航返回最终地址与标题，超时返回 504 |
| [seq-uc14-browser-screenshot](../../models/seq-uc14-browser-screenshot.mmd) | UC-14 | 生成 PNG 产物，摘要与大小可校验，会话关闭后成员仍可下载 |
| [seq-uc15-browser-close](../../models/seq-uc15-browser-close.mmd) | UC-15 | 主动关闭或到期后容器退出并释放容量，重复关闭返回已记录终态 |
| [seq-uc16-cli-query](../../models/seq-uc16-cli-query.mmd) | UC-16 | 成功、失败、进行中、未认证与不存在分别返回稳定退出码 |
| [seq-uc17-mcp](../../models/seq-uc17-mcp.mmd) | UC-17 | MCP 客户端查询资源并发起部署，取得资源与操作标识，后续查询同一终态 |
| [seq-uc23-webhook](../../models/seq-uc23-webhook.mmd) | UC-23 | 失败事件带签名投递，接收端返回 2xx 记为成功，非 2xx 使用同一事件标识重试 |
| [seq-uc24-dashboard](../../models/seq-uc24-dashboard.mmd) | UC-24 | 活动版本、目标状态、实际状态与最近操作分别展示，状态不一致时同时显示 |

## 追溯

追溯链从调研证据 F1 至 F6 开始，经过用户故事 Issue #31 至 #54，到需求 ID、用例编号和模型元素。[追溯矩阵 v1](lesson-04-traceability.md)给出正向映射与模型元素反查表。24 条需求全部有模型元素，24 个用例的系统内对象与成员角色在类图中都有对应类。

## 互查自查

| 检查问题 | 当前结果 |
| --- | --- |
| 类图覆盖所有用例吗 | 23 个分析类覆盖成员角色与全部资源对象，每个用例的系统内对象、数据与操作都能在类图中找到对应元素 |
| 状态图遗漏异常路径吗 | 四张状态图覆盖容量不足、预检失败、就绪失败、取消（实现层 #122）、清理失败、导航超时、到期回收、恢复预算耗尽与幂等重放 |
| 顺序图与用例对应吗 | 19 张顺序图每张只对应一个用例，图内标题与文件名都标明用例编号 |
| 每条需求能追到模型吗 | 24 条需求在追溯矩阵中都有至少一个类、状态图或顺序图 |
| 模型是否过细 | 类不记录数据库字段、实现签名与框架类型，状态图不展开实现细节，顺序图不展开内部函数调用 |

## 评审问题

请老师重点确认以下内容。

| 问题 | 当前依据 |
| --- | --- |
| 分析类数量与粒度是否合适 | 23 个类覆盖项目、发布、执行、访问、操作与通知，未引入框架类型 |
| Worker 版本与容器执行的状态划分是否符合预期 | 两张状态图区分候选、活动、失败、排空、清理与恢复 |
| 顺序图是否覆盖关键失败路径 | 发布失败、激活冲突、单写者冲突、导航超时、清理失败与重试均有描述 |
| 追溯矩阵的模型元素列是否足够具体 | 每条需求列出类名、状态图或顺序图，模型文件可以反查需求 |
| SRS v1.0 发布材料是否完整 | 发布说明见 [SRS v1.0 发布说明](srs-v1.0-release.md) |
