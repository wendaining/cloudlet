# 第 6 课概要设计规约

状态为概要设计 v1.0 草案，待课程评审签字。本文把第 5 课课堂展示整理为仓库中的设计文档，依据现有架构、平台设计和运行时设计编写，关联任务 [#394](https://github.com/wendaining/cloudlet/issues/394)。

## 交付物

| 交付物 | 位置 |
| --- | --- |
| 概要设计规约 | 本文 |
| API 契约 | [api/openapi.yaml](../../api/openapi.yaml)，采用 OpenAPI 3.1 |
| 架构决策记录 | [ADR 索引](../adr/README.md) |

## 系统架构

Cloudlet 采用模块化单体架构。管理 API、Gateway、任务模块和部署模块属于同一个 Go 工程，PostgreSQL 保存平台元数据。本地执行端在负责人选择的 Git 目录中工作，Worker、容器和静态站点由独立运行环境承载。

```mermaid
flowchart LR
    subgraph Clients[客户端]
        Web[React 工作台]
        CLI[CLI 与 MCP]
        Visitor[访问者]
    end
    subgraph Go[Go 服务进程]
        API[管理 API<br/>Gin 鉴权与校验]
        Task[任务模块<br/>分派、恢复与验收]
        Deploy[部署模块<br/>版本与路由]
        Scheduler[后台调度器<br/>期限检查与队列恢复]
        Gateway[Gateway<br/>按域名转发]
    end
    DB[(PostgreSQL<br/>项目、任务与执行记录)]
    Executor[本地执行端<br/>Codex 与验收程序]
    Runtime[运行环境<br/>Worker、容器与静态站点]

    Web --> API
    CLI --> API
    API --> Task
    Task --> DB
    API --> Deploy
    Deploy --> DB
    Executor --> API
    Deploy --> Gateway
    Scheduler --> DB
    Visitor --> Gateway
    Gateway --> Runtime
```

管理 API 与 Gateway 分别监听独立端口。管理 API 处理登录会话、项目成员权限和资源变更。Gateway 按域名和路径把公开请求转发到运行环境，读取已经提交的路由快照。

## 进程与并发

Go 进程用独立 goroutine 启动管理 API、后台调度器和 Gateway。收到停止信号后，调度器停止接收新工作，两个 HTTP 服务共用 10 秒的关闭期限。

无状态 Worker 可以从 1 个副本扩展到 2 个副本。扩容按以下顺序执行。

| 步骤 | 正常结果 | 失败处理 |
| --- | --- | --- |
| 预留资源 | 主机与项目容量写入预留记录 | 容量不足时不创建容器 |
| 启动与就绪 | 新副本通过 HTTP 就绪检查 | 删除新副本并确认释放容量 |
| 更新路由 | 新副本加入路由并轮流接收请求 | 原副本继续提供服务 |

## 模块划分与事务边界

| 层 | 代码位置 | 职责 |
| --- | --- | --- |
| 工作台 | `web/src/work/api.ts` | 提交执行端与任务版本 |
| Gin 路由 | `internal/apigen` | 绑定路径参数与请求结构 |
| 请求处理 | `internal/controlplane` | 校验成员角色与 JSON |
| 任务与执行 | `internal/workboard` | 检查负责人、任务状态与版本，写入执行记录 |

任务分派在 PostgreSQL 写事务中执行，隔离级别为读已提交。事务先锁定任务行，再核对 `expected_version`，随后递增任务版本、插入执行记录并写入 `run_queued` 事件。版本过期时事务回滚并返回 409，不产生新的执行记录。

```mermaid
sequenceDiagram
    participant A as 客户端 A
    participant S as 任务服务与数据库
    participant B as 客户端 B
    A->>S: 分派任务，expected_version=1
    B->>S: 分派任务，expected_version=1
    S->>S: A 取得行锁，更新到版本 2 并创建执行记录
    S-->>A: 201，执行已排队
    S->>S: B 取得行锁后重新核对版本
    S-->>B: 409，当前版本为 2
```

客户端 B 收到 409 后重新读取任务，核对新要求和已有执行。任务已经入队时不再重复分派。

## 数据库设计

数据库 ER 图覆盖任务协作的核心表。

```mermaid
erDiagram
    projects ||--o{ project_members : "拥有"
    projects ||--o{ work_tasks : "包含"
    projects ||--|| work_task_counters : "分配编号"
    work_tasks ||--o{ work_runs : "分派执行"
    work_tasks ||--o{ work_task_events : "记录事件"
    work_runs |o--o{ work_task_events : "关联执行"

    projects {
        uuid id PK
        text name
    }
    project_members {
        uuid project_id PK, FK
        uuid user_id PK, FK
        text role
    }
    work_tasks {
        uuid id PK
        uuid project_id FK
        bigint number
        text title
        text status
        int version
    }
    work_runs {
        uuid id PK
        uuid project_id FK
        uuid task_id FK
        int attempt
        text state
    }
    work_task_events {
        bigint id PK
        uuid project_id FK
        uuid task_id FK
        uuid run_id FK
        text kind
    }
    work_task_counters {
        uuid project_id PK, FK
        bigint next_number
    }
```

关键约束如下。

| 约束 | 作用 |
| --- | --- |
| `work_tasks` 的 `UNIQUE (project_id, number)` | 项目内任务编号唯一 |
| `work_runs` 的 `(project_id, task_id)` 联合外键 | 执行记录与任务属于同一项目 |
| `work_runs` 的 `UNIQUE (task_id, attempt)` | 同一任务的执行轮次不重复 |
| `work_runs_active_idx` 部分唯一索引 | 同一任务最多一条排队或运行中的执行记录 |
| `work_task_events` 的 `run_id` 外键 | 只有与执行轮次有关的事件填写 `run_id` |

数据库满足第三范式。每张表只保存由自身主键决定的事实。任务状态保存在 `work_tasks`，执行状态保存在 `work_runs`，事件表只保存事件内容与引用。执行记录和事件不重复保存任务标题、项目名称等可通过关联得到的字段。

## API 契约

管理 API 使用 REST 与 JSON，完整契约见 [api/openapi.yaml](../../api/openapi.yaml)。Go 通过 `oapi-codegen` 生成服务端接口与客户端，前端通过 `openapi-typescript` 生成类型，CI 检查生成文件与契约一致。

项目资源使用 `/api/v1/projects/{projectID}` 前缀。以下接口对应课堂展示中的任务创建与执行分派流程。

| 方法与路径 | 作用 | 主要请求字段 | 成功响应 | 主要错误 |
| --- | --- | --- | --- | --- |
| `POST /api/v1/projects/{projectID}/tasks` | 创建任务 | `title` | 201，返回 `id`、`status`、`version` | 400、403、404 |
| `POST /api/v1/projects/{projectID}/tasks/{taskID}/runs` | 分派执行 | `agent`、`expected_version` | 201，返回 `task_id`、`attempt`、`state` | 400、403、404、409 |

常用错误码包括 400 参数不合法、401 未登录、403 缺少写权限、404 非项目成员或资源不存在、409 版本已过期或状态冲突。

```mermaid
sequenceDiagram
    participant UI as 工作台
    participant API as 管理 API
    participant DB as PostgreSQL
    UI->>API: POST /tasks，title
    API->>DB: 写入任务
    DB-->>API: 任务记录
    API-->>UI: 201，id、status=ready、version=1
    UI->>API: POST /tasks/{taskID}/runs，agent、expected_version=1
    API->>DB: 锁定任务行并核对版本，插入执行记录
    DB-->>API: 版本更新为 2
    API-->>UI: 201，task_id、attempt=1、state=queued
```

## 设计评审检查

| 检查项 | 结果 | 依据 |
| --- | --- | --- |
| 架构决策是否有 ADR | 有 5 条 | [ADR 索引](../adr/README.md) |
| API 是否有 OpenAPI 文档 | 有 | [api/openapi.yaml](../../api/openapi.yaml) |
| 数据库是否满足第三范式 | 满足 | 表职责与引用说明 |
| 失败路径是否明确 | 容量不足不启动，就绪失败清理并释放，版本冲突回滚并返回 409 | [执行环境设计](../runtime-design.md)、[任务协作](../workboard.md) |
| 课程评审签字 | 待评审 | 评审签字表 |

## 评审签字

课程评审：姓名待填写，结论待填写，日期待填写。

项目负责人：姓名待填写，结论待填写，日期待填写。

## 参考文档

- [架构概览](../architecture.md)
- [技术栈](../technology-stack.md)
- [平台资源与部署设计](../platform-design.md)
- [执行环境设计](../runtime-design.md)
- [任务协作](../workboard.md)
- [API 契约](../../api/openapi.yaml)
