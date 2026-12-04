# 第 4 课分析模型包

本文是软件工程课程设计第 4 课的分析模型说明，依据[需求规约](lesson-03-srs.md)与[追溯矩阵 v1](lesson-04-traceability.md)编写，关联任务 [#309](https://github.com/wendaining/cloudlet/issues/309)。模型源文件位于 [models/README.md](../../models/README.md)。

本文直接嵌入课堂要讲的 Mermaid 图，支持 Mermaid 的 Markdown 查看器打开后即可展示。课堂按讲解路线展开，其余模型作为备查。

## 模型清单

| 视图 | 课堂位置 | 源文件 |
| --- | --- | --- |
| 类图 | [类模型](#class-model) | [class-model.mmd](../../models/class-model.mmd) |
| Worker 版本状态图 | [Worker 版本状态](#state-worker) | [state-worker-deployment.mmd](../../models/state-worker-deployment.mmd) |
| 容器执行状态图 | [容器执行状态](#state-container) | [state-container-execution.mmd](../../models/state-container-execution.mmd) |
| 浏览器会话状态图 | [浏览器会话状态](#state-browser) | [state-browser-session.mmd](../../models/state-browser-session.mmd) |
| 操作记录状态图 | [操作记录状态](#state-operation) | [state-operation.mmd](../../models/state-operation.mmd) |
| 顺序图 | [顺序模型](#sequence-model) | [models/README.md](../../models/README.md) 所列的 `seq-*.mmd` |

## 课堂讲解路线

| 顺序 | 展示内容 | 跳转 | 时间 |
| --- | --- | --- | --- |
| 1 | 类图全貌 | [类模型](#class-model) | 4 分钟 |
| 2 | Worker 版本状态图 | [Worker 版本状态](#state-worker) | 3 分钟 |
| 3 | 容器执行状态图 | [容器执行状态](#state-container) | 3 分钟 |
| 4 | 三条顺序图 | [Worker 发布](#seq-uc04)、[容器启动](#seq-uc10)、[浏览器会话](#seq-uc13) | 4 分钟 |
| 5 | 追溯矩阵 | [追溯矩阵 v1](lesson-04-traceability.md) | 2 分钟 |

<a id="class-model"></a>

## 类模型

类图包含 23 个分析类，按六组职责阅读。先指项目、Worker、容器、浏览器会话四个核心对象，再指 Operation 与 Route 两条横切线。

| 分组 | 关键类 | 职责 |
| --- | --- | --- |
| 授权 | `User`、`Session`、`Project`、`ProjectMember`、`ProjectQuota` | 登录、项目边界、角色与配额 |
| 发布 | `Worker`、`Deployment`、`Artifact`、`SecretVersion` | 不可变版本、产物与绑定 |
| 执行 | `DurableNamespace`、`DurableObject`、`Container`、`ContainerConfig`、`Volume`、`Execution` | DO 状态、容器配置、数据卷与实际执行 |
| 访问 | `BrowserSession`、`BrowserPage`、`Route`、`Gateway` | 浏览器页面、域名路由与请求转发 |
| 操作 | `Operation`、`CapacityReservation` | 幂等操作、阶段推进与容量预留 |
| 通知 | `WebhookSubscription`、`WebhookEvent` | 失败事件、签名与投递结果 |

```mermaid
classDiagram
    direction TB

    class User["用户账号"] {
        +string accountID
        +string email
        +bool enabled
        +login(credential) Session
        +logout() void
    }

    class Session["登录会话"] {
        +string sessionID
        +string accountID
        +datetime expiresAt
        +validate() bool
    }

    class Project["项目"] {
        +string projectID
        +string name
        +addMember(account, role) ProjectMember
        +reserve(request) CapacityReservation
    }

    class ProjectMember["项目成员"] {
        +Role role
        +checkPermission(action) bool
    }

    class ProjectQuota["项目配额"] {
        +int cpuMilli
        +int memoryBytes
        +int instanceLimit
        +adjust(limits) void
    }

    class Worker["Worker"] {
        +string workerID
        +string name
        +string activeDeploymentID
        +deploy(module, bindings) Deployment
        +activate(deployment) Operation
    }

    class Deployment["部署版本"] {
        +string deploymentID
        +string artifactDigest
        +string runtimeVersion
        +datetime compatibilityDate
        +Binding[] bindings
        +preflight() PreflightResult
    }

    class Artifact["产物"] {
        +string sha256
        +int size
        +string mediaType
        +open() Stream
    }

    class DurableNamespace["DO 命名空间"] {
        +uuid namespaceID
        +string ownerExecutionID
        +handover(target) HandoverResult
    }

    class DurableObject["DO 对象"] {
        +string objectID
        +read(key) Value
        +write(key, value) void
        +increment(key) int
    }

    class Container["容器资源"] {
        +string containerID
        +string name
        +ContainerConfig activeConfig
        +start(config) Operation
        +stop() Operation
    }

    class ContainerConfig["容器配置版本"] {
        +int configVersion
        +string imageDigest
        +int port
        +int cpuMilli
        +int memoryBytes
        +Volume[] volumes
        +Binding[] bindings
    }

    class Volume["数据卷"] {
        +string volumeName
        +string mountPath
        +bool writable
        +string ownerExecutionID
    }

    class Execution["执行实例"] {
        +string executionID
        +int generation
        +ExecutionState state
        +observe() Observation
    }

    class BrowserSession["浏览器会话"] {
        +string sessionID
        +datetime expiresAt
        +string endpoint
        +navigate(url) PageResult
        +screenshot() Artifact
        +close() void
    }

    class BrowserPage["浏览器页面"] {
        +string pageID
        +string url
        +string title
        +close() void
    }

    class SecretVersion["凭据版本"] {
        +string secretName
        +int version
        +string ciphertext
        +decrypt(scope) string
    }

    class Operation["操作记录"] {
        +string operationID
        +string action
        +string idempotencyKey
        +OperationStage stage
        +OperationResult result
        +advance(stage, result) void
    }

    class Route["项目路由"] {
        +string host
        +string pathPrefix
        +string target
        +string projectID
    }

    class Gateway["Gateway"] {
        +RouteSnapshot snapshot
        +replaceRoutes(routes) void
        +forward(request) Response
    }

    class CapacityReservation["容量预留"] {
        +string executionID
        +int cpuMilli
        +int memoryBytes
        +reserve() void
        +release() void
    }

    class WebhookSubscription["Webhook 订阅"] {
        +string endpointURL
        +string signingKeyID
        +bool enabled
    }

    class WebhookEvent["Webhook 事件"] {
        +string eventID
        +string signature
        +datetime occurredAt
        +deliver() DeliveryResult
    }

    User "1" -- "0..*" Session : 建立
    User "1" -- "0..*" ProjectMember : 参与
    Project "1" *-- "0..*" ProjectMember : 授权
    Project "1" *-- "0..*" Worker : 拥有
    Project "1" *-- "0..*" Container : 拥有
    Project "1" *-- "0..*" BrowserSession : 拥有
    Project "1" *-- "0..*" Operation : 记录
    Project "1" *-- "0..*" Route : 发布
    Project "1" *-- "0..1" ProjectQuota : 限制
    Project "1" *-- "0..*" CapacityReservation : 占用
    Project "1" *-- "0..*" WebhookSubscription : 配置
    Project "1" *-- "0..*" SecretVersion : 保存
    Worker "1" *-- "0..*" Deployment : 版本
    Worker "1" *-- "0..*" DurableNamespace : 声明
    Deployment "0..*" --> "1" Artifact : 引用
    Deployment "0..*" --> "0..*" SecretVersion : 固定版本
    DurableNamespace "1" *-- "0..*" DurableObject : 承载
    Container "1" *-- "0..*" ContainerConfig : 配置
    Container "1" *-- "0..*" Execution : 执行
    Container "1" *-- "0..*" Volume : 声明
    ContainerConfig "0..*" --> "0..*" Volume : 挂载
    Volume "0..1" -- "0..1" Execution : 写者
    BrowserSession "1" -- "1" Execution : 运行于
    BrowserSession "1" *-- "0..*" BrowserPage : 打开
    BrowserSession "1" --> "0..*" Artifact : 产出
    Execution "1" -- "0..1" CapacityReservation : 占用
    Operation "1" --> "0..1" Execution : 观测
    Operation "1" --> "0..*" WebhookEvent : 触发
    Route "0..*" -- "1" Gateway : 加载
    Gateway ..> Route : 读取快照
```

关系重点看三处：`Project` 拥有各类资源，`Execution` 同时服务容器与浏览器会话，`Operation` 贯穿发布、启动、停止与通知。

<a id="state-model"></a>

## 状态模型

状态图使用状态、事件、守卫条件与动作四个要素。每个状态都有进入路径，除终态外都有离开路径。

<a id="state-worker"></a>

### Worker 版本状态

从候选版本 B 讲到激活，重点停在预检失败、就绪失败与控制器恢复三个分支。

```mermaid
stateDiagram-v2
    state "已接收" as received
    state "已保存" as saved
    state "预检中" as preflighting
    state "准备执行" as preparing
    state "候选就绪" as ready
    state "激活中" as activating
    state "活动版本" as active
    state "排空中" as draining
    state "已停止" as stopped
    state "失败" as failed
    state "恢复核对" as recovering

    [*] --> received
    received --> saved : 保存产物与不可变配置
    saved --> preflighting : 校验模块、绑定与迁移
    preflighting --> preparing : 预检通过
    preflighting --> failed : 模块或绑定不兼容
    preparing --> ready : 真实 workerd 就绪
    preparing --> failed : 启动失败或就绪超时
    ready --> activating : 开发者激活
    activating --> active : 路由快照生效
    activating --> failed : 发布序号冲突或快照失败
    active --> draining : 新版本激活
    draining --> stopped : 在途请求排空
    active --> recovering : 控制器重启
    preparing --> recovering : 控制器重启
    recovering --> ready : 接管候选执行
    recovering --> failed : 配置不一致或执行缺失
    active --> active : 重复激活返回原结果
    failed --> [*]
    stopped --> [*]

    note right of failed
        失败版本保留失败原因
        原活动版本与域名继续服务
    end note

    note right of active
        同一项目的发布操作串行
        激活事务校验活动版本与发布序号
    end note
```

<a id="state-container"></a>

### 容器执行状态

从容量预留讲到运行，再讲停止、清理待确认、取消与异常退出恢复。

```mermaid
stateDiagram-v2
    state "已登记" as requested
    state "容量已预留" as admitted
    state "启动中" as starting
    state "就绪探测" as probing
    state "运行中" as running
    state "停止中" as stopping
    state "清理待确认" as cleanup_pending
    state "已停止" as stopped
    state "已拒绝" as rejected
    state "已取消" as cancelled
    state "失败" as failed
    state "恢复核对" as recovering
    state "异常退出处理" as recovering_after_exit
    state "观测缺失" as absent

    [*] --> requested
    requested --> admitted : 主机与项目容量预留成功
    requested --> rejected : 容量不足或归属冲突
    admitted --> starting : 准备镜像并创建容器
    admitted --> cancelled : 取消尚未就绪的启动
    starting --> probing : Docker 容器运行
    starting --> failed : 镜像准备或启动失败
    starting --> cancelled : 取消尚未就绪的启动
    probing --> running : HTTP 就绪且路由生效
    probing --> failed : 探测超时、容器退出或端口未发布
    probing --> cancelled : 取消尚未就绪的启动
    running --> stopping : 停止或删除
    stopping --> stopped : 容器删除且容量释放
    stopping --> cleanup_pending : 容器删除或容量释放失败
    cleanup_pending --> stopping : 使用同一幂等键重试
    running --> recovering : 控制器重启
    recovering --> running : 接管原容器
    recovering --> failed : 配置不一致或执行缺失
    running --> recovering_after_exit : 非零退出或内存超限
    recovering_after_exit --> starting : 恢复预算内创建新执行
    recovering_after_exit --> failed : 超出恢复预算
    running --> absent : Docker 中观测不到容器
    absent --> failed : 记录失败并释放容量
    rejected --> [*]
    cancelled --> [*]
    failed --> [*]
    stopped --> [*]

    note right of running
        可写数据卷只允许一个运行中的执行写入
        只读卷可以与源容器同时挂载
    end note

    note right of cleanup_pending
        清理结果未确认时保留容量
        后续检查或重复请求继续清理
    end note
```

<a id="state-browser"></a>

### 浏览器会话状态

从创建讲到导航、截图、关闭与到期回收。

```mermaid
stateDiagram-v2
    state "已登记" as requested
    state "启动中" as starting
    state "可用" as ready
    state "导航中" as navigating
    state "截图中" as capturing
    state "关闭中" as closing
    state "清理待确认" as cleanup_pending
    state "已关闭" as closed
    state "已拒绝" as rejected
    state "失败" as failed

    [*] --> requested
    requested --> starting : 容量预留成功
    requested --> rejected : 容量不足或宿主能力缺失
    starting --> ready : Chromium 与会话页面就绪
    starting --> failed : 容器启动或就绪失败
    ready --> navigating : 导航到 HTTP 或 HTTPS 页面
    navigating --> ready : 返回最终地址与标题
    navigating --> failed : 导航超时或页面崩溃
    ready --> capturing : 请求截图
    capturing --> ready : 生成 PNG 产物
    capturing --> failed : 页面不可截图或超出上限
    ready --> closing : 开发者关闭
    ready --> closing : 到达绝对期限
    failed --> closing : 回收容器
    closing --> closed : 容器退出且容量释放
    closing --> cleanup_pending : 容器删除或容量释放失败
    cleanup_pending --> closing : 后续检查重试
    closed --> [*]
    rejected --> [*]

    note right of ready
        导航、截图与关闭共用会话期限
        关闭后已保存产物仍可由项目成员下载
    end note
```

<a id="state-operation"></a>

### 操作记录状态

从接收到成功或失败，重点看阶段推进与幂等重放。

```mermaid
stateDiagram-v2
    state "已接收" as received
    state "已保存" as saved
    state "已预检" as preflighted
    state "已准备" as prepared
    state "已激活" as activated
    state "成功" as succeeded
    state "失败" as failed

    [*] --> received
    received --> saved : 保存不可变输入
    saved --> preflighted : 预检通过
    preflighted --> prepared : 执行实例就绪
    prepared --> activated : 活动版本或所有权切换
    activated --> succeeded : 路由快照生效
    received --> failed : 输入、权限或幂等键冲突
    saved --> failed : 产物或配置保存失败
    preflighted --> failed : 预检失败
    prepared --> failed : 就绪失败
    activated --> failed : 激活或快照失败
    received --> received : 相同幂等键重放
    succeeded --> [*]
    failed --> [*]

    note right of failed
        确定失败且副作用清理完成后释放容量
        结果不明时保留预留并继续观测
    end note
```

DO 命名空间交接（NFR-04）当前由类图中的 `DurableNamespace` 表达，未展开为独立状态图。容器执行的取消路径来自实现层 #122，SRS v1.0 没有取消需求，因此不计入 24 条需求的追溯。

<a id="sequence-model"></a>

## 顺序模型

课堂只展开三条主链，其余顺序图按提问从追溯矩阵跳转。

<a id="seq-uc04"></a>

### UC-04 部署 Worker

```mermaid
sequenceDiagram
    title UC-04 部署 Worker
    autonumber
    actor D as 开发者
    participant API as 管理API
    participant O as 操作记录
    participant A as 产物存储
    participant C as 容量服务
    participant W as workerd

    D->>API: POST 部署模块、绑定与兼容配置
    API->>O: 按幂等键登记操作
    API->>A: 保存模块与部署清单
    API->>API: 校验绑定、运行时能力与资源预算
    API->>C: 预留 CPU、内存与实例
    C-->>API: 预留成功
    API->>W: 启动预检与候选执行
    alt 预检与就绪成功
        W-->>API: 真实端点就绪
        API->>O: 操作成功
        API-->>D: 部署标识与操作标识
    else 预检或就绪失败
        W-->>API: 失败原因
        API->>W: 清理候选执行
        W-->>API: 候选执行已清理
        API->>C: 确认清理后释放容量
        API->>O: 操作失败
        API-->>D: 失败原因与原版本保持活动
    end
    note over API: 首次发布在候选就绪后自动激活，后续版本由 UC-05 显式激活
```

<a id="seq-uc10"></a>

### UC-10 启动容器

```mermaid
sequenceDiagram
    title UC-10 启动容器
    autonumber
    actor D as 开发者
    participant API as 管理API
    participant O as 操作记录
    participant C as 容量服务
    participant K as Docker
    participant R as 路由服务
    participant G as Gateway
    actor U as 应用调用方

    D->>API: POST 镜像摘要、端口、配额与数据卷声明
    API->>O: 按幂等键登记操作
    API->>API: 校验摘要、端口、域名与挂载声明
    API->>C: 预留主机与项目容量
    alt 容量预留成功
        C-->>API: 预留成功
        API->>K: 按摘要准备镜像
        API->>K: 创建并启动容器
        K-->>API: 容器运行并发布回环端点
        API->>K: 执行 HTTP 就绪探测
        alt 就绪成功
            K-->>API: 200 至 399
            API->>R: 事务登记活动执行与项目根路由
            R->>G: 应用路由快照
            G-->>R: 快照生效
            API->>O: 操作成功
            API-->>D: 容器标识与操作标识
            U->>G: GET 项目域名
            G->>K: 转发到容器
            K-->>G: 容器响应
            G-->>U: 返回响应
        else 就绪失败
            K-->>API: 探测失败
            API->>K: 停止并删除已创建容器
            API->>C: 确认清理后释放容量
            API->>O: 操作失败
            API-->>D: 失败原因与操作标识
        end
    else 容量预留失败
        C-->>API: 容量不足
        API->>O: 操作失败
        API-->>D: 容量不足与操作标识
    end
```

<a id="seq-uc13"></a>

### UC-13 创建浏览器会话并导航

```mermaid
sequenceDiagram
    title UC-13 创建浏览器会话并导航
    autonumber
    actor D as 开发者
    participant API as 管理API
    participant O as 操作记录
    participant C as 容量服务
    participant K as Docker
    participant B as Chromium与Playwright

    D->>API: 创建浏览器会话
    API->>O: 按幂等键登记操作
    API->>C: 预留浏览器容量
    C-->>API: 预留成功
    API->>K: 启动会话容器并设置绝对期限
    K->>B: 启动 Chromium 与会话页面
    B-->>API: readyz 就绪
    API-->>D: 会话地址与期限
    D->>API: POST /navigate
    API->>B: 打开 HTTP 或 HTTPS 页面
    B-->>API: 最终地址与标题
    API-->>D: 页面结果
    note over B: 导航超时返回 504，会话关闭后页面不可继续使用
```

其余 16 张顺序图分别对应 UC-01、UC-02、UC-03、UC-05、UC-06、UC-07、UC-08、UC-09、UC-11、UC-12、UC-14、UC-15、UC-16、UC-17、UC-23、UC-24，文件与用例的对应关系见[追溯矩阵 v1](lesson-04-traceability.md)。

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
