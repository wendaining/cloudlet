# 任务协作

一项任务保留原始要求、负责人、下一步、检查项、依赖、决策和结果。每次交接先读取任务详情。先核实已经完成的检查，再处理下一步。把能复用的结论写入知识库，并关联来源任务。目标页按已完成的关联任务计数，评审记录单独说明目标是否达成。

## 从同一项任务继续

在已登录的管理会话中设置 CLOUDLET_COOKIE 和项目编号。命令中的任务 ID 使用创建结果里的 id。项目内编号只供阅读。

```sh
cloudlet tasks create --project "$PROJECT" --title '核对预览页' \
  --description '匿名访问预览页可以看见本次发布版本' --next-step '检查首页' --output json
cloudlet tasks get "$TASK" --project "$PROJECT" --output json
cloudlet tasks transition "$TASK" --project "$PROJECT" --action start --expected-version 1
cloudlet tasks checklist add "$TASK" '核对公开页面的版本' --project "$PROJECT"
cloudlet inbox --output json
```

每次提交任务、目标或知识条目的修改都带上读取到的版本。收到 HTTP 409 后重新读取，检查他人已经提交的变化。详情中的 available_actions 根据权限、依赖和检查项计算。项目所有者和开发者可以修改任务，查看者只能读取并答复发给自己的请求。非成员访问项目资源返回 404。

## 任务如何继续

| 事件 | 结果 |
| --- | --- |
| 增加尚未完成的前置任务 | 下游进入等待。系统拒绝循环依赖 |
| 完成或移除最后一个前置任务 | 只等待依赖的任务恢复就绪。人工等待原因继续保留 |
| 提交评审或发起阻塞请求 | 请求进入接收人的收件箱。最后一项阻塞请求解决后，系统再次检查依赖和等待原因 |
| 完成检查并提交结果 | 任务进入完成状态，目标进度随之更新 |
| 关闭任务 | 保存关闭原因。关闭的任务无法满足下游的完成条件 |
| 重新打开任务 | 保留历史活动，重新计算上下游任务的等待状态 |

任务活动按事件编号倒序读取。每次操作记录操作者和时间。重复提交内容相同的答复只保留一份。已处理的请求拒绝不同的答复。

## 接口

项目资源使用 `/api/v1/projects/{projectID}` 前缀。完整参数见 [OpenAPI](../api/openapi.yaml)。CLI 和 MCP 通过 pkg/client 使用同一管理 API。MCP 地址为 `/mcp`，使用调用人的管理会话。

| 工作 | HTTP 资源 | MCP 工具 |
| --- | --- | --- |
| 任务 | tasks、transitions | list_tasks、get_task、create_task、update_task、transition_task |
| 任务组 | plans、plans/{planID} | create_work_plan、list_work_plans、get_work_plan、update_work_plan |
| 活动 | activity | list_task_activity、add_task_activity |
| 项目活动 | /api/v1/projects/{projectID}/activity | list_project_activity |
| 任务关注 | tasks/{taskID}/watch | get_task_watch、change_task_watch |
| 个人更新 | /api/v1/inbox/watches、/api/v1/inbox/updates | list_watched_tasks、list_watched_updates |
| 已处理的请求 | /api/v1/inbox/history | list_inbox_history |
| 检查项 | checklist | add_checklist_item、update_checklist_item、remove_checklist_item |
| 依赖 | dependencies | add_task_dependency、remove_task_dependency |
| 决策与评审 | requests | request_decision、answer_request、withdraw_request |
| 个人收件箱 | /api/v1/inbox | list_inbox |
| 目标 | goals、reviews | list_goals、get_goal、create_goal、update_goal、record_goal_review、link_goal_task、unlink_goal_task |
| 知识库 | knowledge | list_knowledge、get_knowledge、create_knowledge、update_knowledge |
| 任务引用的知识 | tasks/{taskID}/knowledge | pin_task_knowledge、unpin_task_knowledge |

知识条目支持标签、文本搜索、来源任务和归档。归档后仍能通过原 ID 查询。活动、答复和知识条目对项目成员可见，避免写入凭据及含有敏感信息的终端输出。

## 引用知识

例如，第一次发布时确定了交付文件的命名规则。把规则写进知识库，注明来源任务。下次发布时，在普通任务详情选择引用知识，搜索并核对标题、来源、版本和正文。确认后，执行端会读取这个版本。编辑或归档原条目不会改变已经确认的内容。

项目所有者和开发者可以在分派前添加或移除引用。排队或执行期间需先取消执行。已完成、已关闭的任务保留引用供查阅。评测任务不能引用知识。每项任务最多引用 5 条，标题和正文合计最多 16000 个字符。超出限制时整个请求失败。

```sh
cloudlet knowledge get "$ENTRY" --project "$PROJECT" --output json
cloudlet tasks get "$TASK" --project "$PROJECT" --output json
cloudlet tasks knowledge pin "$TASK" "$ENTRY" --project "$PROJECT" \
  --expected-version "$TASK_VERSION" --entry-version "$ENTRY_VERSION"
```

对应的 POST 请求同时核对任务和知识版本。新引用的 `id` 是引用编号，`entry_id` 是原条目的编号。切换版本时，先移除旧引用，再核对新版。每次变更都会更新任务版本，在活动中登记操作者、标题、条目编号与版本。移除后，后续执行不再收到此引用。

```sh
cloudlet tasks get "$TASK" --project "$PROJECT" --output json
cloudlet tasks knowledge unpin "$TASK" "$REFERENCE" --project "$PROJECT" \
  --expected-version "$CURRENT_TASK_VERSION"
```

对应接口为 `DELETE tasks/{taskID}/knowledge/{referenceID}?expected_version=N`。从任务详情的 `knowledge` 数组读取引用编号，从 `task.version` 读取当前任务版本。

## 关注任务和回顾决策

进入执行记录，选择项目活动，可以按登记顺序查看不同任务的最新进展。勾选只看请求与决策，查阅原始问题、答复和撤回原因。点击来源任务打开对应的请求页签。

项目成员在任务标题下选择关注任务。收件箱的更新页签显示关注后新增的活动，逐条工具日志保留在执行轨迹和项目活动中。标记已读只影响该任务截至所选活动的更新。其他任务和之后到达的活动保持未读。自己答复或撤回请求及由此解除阻塞的记录按已读显示。

导航栏中，收件箱右侧的数字表示待答复请求数，图标上的圆点表示有未读更新。打开收件箱时优先显示待答复请求。没有待答复请求且有未读更新时，直接打开更新页签。提交答复和标记已读都会保留当前页签。

已关注页签列出所有关注的任务，包括尚无更新的任务。停止关注会移除该任务的个人更新，重新关注从当时开始。关注和已读状态只属于当前账号，不修改任务版本。项目移除成员时删除对应的关注关系。收件箱的已处理页签显示当前项目成员收到或处理过的答复和撤回记录。

GET 和 POST tasks/{taskID}/watch 分别查询与更新关注状态。POST 使用以下请求体。

| 操作 | 请求体 | 行为 |
| --- | --- | --- |
| 关注 | `{"action":"watch"}` | 重复关注保留已有更新和阅读位置 |
| 标记已读 | `{"action":"read","through_event_id":18}` | 使用列表中的实际活动编号，旧编号不会将阅读位置回退。其他任务或关注范围外的记录返回 404 |
| 停止关注 | `{"action":"unwatch"}` | 重复执行保留未关注状态 |

项目活动使用 decisions_only 筛选请求与决策。个人更新使用 unread_only 筛选未读事件。活动、更新、请求历史与关注列表均接受 before 和 limit。首次查询省略 before，后续传入同一列表上一页的 next_before。每页默认 50 条，最多 100 条。

## 批量分派任务

打开任务板的任务组视图，选择新建任务组。填入名称、执行端、并发上限和共同要求。可以按行粘贴任务标题，也可以选择已有任务。选中清单中的任务后，可编辑说明、指定执行端、选择前置任务和启用人工验收。需要先核对整组任务时，勾选创建后暂停领取。

在卡片上选择分派给成员，接收人须有项目写入权限。创建后卡片显示待认领。指定成员点击认领任务后，可以手动完成工作，或在任务详情中选择自己的执行端。任务组暂停时仍能认领，恢复调度后执行端才能开始工作。

管理 API 在任务组的任务输入中接收 `assignee_id`。该字段不能与 `agent` 同时指定。成员用当前任务版本提交 `accept_card` 转换，随后可通过原有的分派接口排队。各账号分别领取自己的队列，同名执行端不会互相领取任务。整个任务组共用并发上限。改派前先取消已有执行，重新指定成员将清除原认领记录。原成员失去写入权限时，服务撤销对应执行权。

清单为空时可以导入 UTF-8 JSON 文件，例如[构建报告](build-report.json)。文件使用下方新任务格式。省略 request_id 时页面为本次创建生成编号。导入只填写表单，核对执行端、依赖和验收条件后点击创建任务组。已有任务通过页面中的已有任务选择器添加。

任务组列表会自动读取其他客户端新建的任务组，当前选择保存在页面地址中。执行进度按等待与排队、执行中、需要处理和已完成显示。多名执行端参与时，可以切换到按执行端查看。共享任务在领取后移入实际执行端所在列。选择执行端名称可以复制该组的[本地启动命令](agent-runner.md#并行执行任务组)。

在依赖图中选择任务打开详情，从详情可以回到原任务组。实线表示已完成的前置关系。按任务名称、标识或执行端查找时，图中保留相关的前置和下游任务。

超过 12 项任务时，依赖图先显示一项任务及其前置和直接下游。用定位按钮逐项追溯，或选择完整依赖图查看全组。

同一任务组可以包含独立任务和相互依赖的任务。比如先让两名执行端分别核对目录与静态资源，再由发布执行端汇总结果。通过项目的 POST plans 提交以下 JSON。

```json
{
  "request_id": "6b184ca0-fc0b-4d33-a964-b531184b89dc",
  "title": "核对发布版本",
  "instructions": "在完成结果中写明服务名和完整构建编号",
  "agents": ["catalog", "assets", "release"],
  "max_parallel": 2,
  "tasks": [
    { "key": "catalog", "title": "核对目录版本", "agent": "catalog" },
    { "key": "assets", "title": "核对静态资源版本", "agent": "assets" },
    {
      "key": "summary",
      "title": "核对两份构建编号并汇总",
      "agent": "release",
      "depends_on": ["catalog", "assets"]
    }
  ]
}
```

将请求保存为 plan.json。CLI 也可以从标准输入读取 JSON，文件名填写 `-`。下列命令中的 PLAN 取自 plan.id，VERSION 取自最近一次读取的 plan.version。

```sh
cloudlet tasks plans create plan.json --project "$PROJECT" --output json
cloudlet tasks plans list --project "$PROJECT"
cloudlet tasks plans get "$PLAN" --project "$PROJECT"
cloudlet tasks plans update "$PLAN" --project "$PROJECT" --expected-version "$VERSION" --state paused
```

每次提交生成一个 request_id。结果不明时使用相同编号和内容重试，服务会返回原任务组的当前进度。每组支持 1 至 200 项任务、最多 2000 条依赖和 1 至 32 个执行端名称，请求体上限为 256 KiB。任务标识 key 在组内唯一，可以引用写在后面的任务。已有任务使用 task_id 和 expected_version 代替标题、说明和优先级。每项任务只属于一个任务组。

使用 `cloudlet tasks list --plan-candidate --project "$PROJECT"` 查找可以加入新组的任务。GET tasks 和 list_tasks 对应的筛选参数是 plan_candidate。可选任务由本人负责或尚未分配，符合排队条件，且尚未归组或分派。

所有任务、依赖和排队记录在一个事务中保存。服务会核对已有任务的负责人、版本、可分派状态和已有依赖。只要有一项无效，整个请求就会回滚。领取时，执行端会收到共同要求和直接前置任务的完成结果。

任务可指定一个执行端。省略 agent 的任务由本组任一执行端领取。排队时按任务顺序轮流选择初始队列，领取后显示实际执行端。账号与项目范围和普通分派相同。max_parallel 限制本组同时执行的任务数，范围为 1 至 32。降低上限后，现有执行继续，到达新上限以下才开始新任务。

执行端可在 verification.git_commit 中提交本地验收版本。等待人工验收时，版本记录在对应的执行中。任务完成后，下游可以通过 blocker_commit 读取该版本。重新打开前置任务会清除当前版本，历次执行记录保留。

GET plans 按创建顺序倒序分页，使用 limit 和 before。GET plans/{planID} 在同一数据库快照中读取任务、前置关系、最近一次执行和待答复请求。分派人可用 PATCH plans/{planID} 提交 expected_version 和新的 max_parallel 或 state。

| 状态 | 任务如何继续 |
| --- | --- |
| running | 空闲执行端按优先级、截止时间和排队时间领取符合条件的任务 |
| paused | 当前执行继续，暂停领取。创建时指定 paused 为 true 可以先核对任务组 |
| stopped | 收回当前执行权，正在处理的任务重新排队。切换到 running 后允许继续 |

每项任务可以设置 `"review": true`。本地程序通过后，分派人在收件箱或任务详情中核对结果与验收记录。选择验收通过会完成任务并检查下游依赖。退回修改会把意见交给下一轮执行端，已经完成的其他分支保留结果。

执行期间要调整前置关系，请先取消本轮执行。验收期间修改任务、增删依赖或重新打开前置任务后，需要退回并重新验收。

通过 CLI 答复时，使用收件箱中带 review_run_id 的请求编号。验收通过使用 approve，退回修改使用 revise。

```sh
cloudlet tasks answer "$REQUEST" --project "$PROJECT" --verdict revise --answer '请补充完整的版本编号'
```

分派人失去项目写入权限时，服务停止任务组并取消未结束的执行。恢复权限后，需要重新分派已取消的任务。

## 执行与接手

负责人给任务选择一个本地执行端名称。执行端只领取同一账号、项目和名称下的工作。未分配的任务在首次分派时归当前账号。等待依赖、定时暂缓和等待答复的任务可以排队，满足条件后才可领取。

分派前可在执行端名称下查看最近联系、排队数和执行中的任务数。同名进程共用队列。没有执行端时可以先分派，再从任务详情打开连接说明。项目所有者和开发者可通过 `GET executors`、`cloudlet agent status` 或 `list_work_executors` 查看本人的记录。隔离评测使用的临时名称不参与统计。

服务按优先级、截止时间和入队时间选择任务。PostgreSQL 行锁和唯一索引保证一项任务最多有一个排队或执行中的记录。每次领取返回独立的执行凭据，服务只存储其摘要。执行端在 45 秒内续约。服务启动时和运行期间每两秒检查到期记录，失联后按任务的剩余次数重新排队。默认允许恢复一次，最多五次。主动取消或报告失败会停止本轮自动执行。

执行端报告事件时携带 replay_key。同一执行、同一编号、同一内容只写入一次。相同编号与不同内容返回 409。服务拒绝失效凭据提交的新事件。接手的会话读取上次保存的下一步、检查项、请求和活动。人工决策会结束当前执行并保留下一次排队记录。被指派的人作答后才可继续。

| 管理 API | 用途 |
| --- | --- |
| POST tasks/{taskID}/runs | 按任务版本分派执行，指定 agent 和可选的 retries |
| GET runs | 按 task_id、requested_by 和 active_only 筛选，使用 next_before 分页 |
| POST runs/claim | 按 agent 领取一项任务。可指定 plan_id 限定任务组，或设置 plans_only 为 true 只领取组内任务。队列为空时返回空对象 |
| POST runs/{runID}/heartbeat | 续约并读取到期时间 |
| POST runs/{runID}/events | 提交检查点、工具活动、产物、决策、成功或失败 |
| POST runs/{runID}/cancel | 分派人或项目所有者取消执行 |

执行管理复用项目路径。MCP 提供 queue_run、list_runs 和 cancel_run。领取和续约由执行端完成。任务详情保留最近 20 次执行和 50 条活动，完整历史可分页读取。`last_checkpoint` 单独返回最后一条执行检查点，不受活动分页影响。工作台取消操作只针对打开确认窗口时的执行编号。

在执行记录中按分派人筛选，勾选只看排队和执行中，可以核对团队当前的工作。点击某一轮执行，工作台会定位到该轮活动。刷新或分享地址会保留选择。站点验收记录可以直接打开来源任务的验收页签。执行与验收列表均在 `sources` 中按任务 UUID 提供本页的项目内编号和当前标题。

完成任务需要本地执行端提交验收程序名称、零退出码和输出的 SHA-256 摘要。该记录由获授权的执行端提供，适用于团队信任的执行环境。任务执行权只约束 Cloudlet 内的结果提交。外部写入需要调用方使用稳定的幂等键，并在接手时核对实际状态。

## 子任务和版本

在任务组卡片中选择子任务与版本。按 Agent 筛选委派、消息、工具、文件改动和审查结果。选择提交编号查看授权的源码、差异、截图和本次执行。新一轮执行没有产生提交时，版本树保留原节点。

点击比较方案，选择两个任务和各自的版本。选中的历史提交只能查看。当前交付可以采集真实截图、打开互动预览或执行投票验收。浏览器验收会投出一票，在专用的演示项目中使用。接口和授权范围见[协作与验收](agent-collaboration.md)。

## 站点验收与重验

项目成员可以把一个任务关联到本站已发布的静态站点。项目所有者或开发者指定站点名、预期出现的正文和当前任务版本。管理服务访问本机 Gateway 的站点首页，只在 HTTP 200 且响应正文包含指定文本时记录通过。检查不跟随重定向，响应上限为 2 MiB。它验证响应正文，动态渲染结果需要用浏览器另行检查。

```sh
cloudlet tasks check-site "$TASK" --project "$PROJECT" --expected-version "$VERSION" \
  --site courses --contains '课程目录'
```

每次验收保留当时的任务要求摘要、站点与发布版本、产物摘要、主域名、发布修订时间、运行实例、数据库结构版本、验收程序版本、HTTP 状态和响应摘要。正文与凭据不保存。后续读取时，changes 逐项列出变化的条件。历史 passed 只表示当次结果。当前依据发生变化或上次验收未通过时，完成操作返回 409。已经结束的任务保留原结果和重验提示。

使用 `POST tasks/{taskID}/checks` 发起验收。使用 `GET checks` 查看每个任务最近一次验收，传入 task_id 时查看该任务的历史记录。两个接口使用项目路径。MCP 工具为 check_site 和 list_checks。本地执行端在任务已有站点验收条件时，会先执行本地程序，再复验已发布的站点。

项目成员可以用 `GET checks/{checkID}/page` 打开该次验收的首页。服务从原版本读取归档，核对 ZIP 摘要和 Gateway 当时返回的首页摘要。首页使用 UTF-8 编码，最大 2 MiB。浏览器在独立沙箱中显示 HTML、内嵌样式与内嵌图片，禁止执行脚本、提交表单和加载外部资源。切换站点版本后，原链接仍指向当时的首页。历史版本需要保留对应归档。

排队期间可以修改验收条件和检查项。执行端领取后，手工修改返回 409。执行端调用验收接口时同时提交 `run_id` 和 `lease_token`，服务会在访问站点前和保存结果时核对本轮执行权。已有条件只能原样复验。手工调整时，先取消当前执行，再修改并重新分派。发布和复验前请将 CLI 与管理服务同时升级到支持这两个字段的版本。

## 浏览器工作台

从首页登录后进入上次访问且仍有权限的项目。没有可用项目时，先在全部项目中创建一个项目。项目工具集中提供成员与设置、运行资源、静态站点、操作历史和 Browser Run。

打开项目工具中的运行资源，按类型、名称、地址或编号查找 Worker 和容器。列表区分目标状态和 Docker 实际观测结果，每十秒重新查询一次。选中一项可查看完整编号、最近操作、失败说明与各副本状态，当前筛选和详情保存在页面地址里。只看异常用于查找实际状态或运行副本数与要求不符的资源。

| 页面 | 操作 |
| --- | --- |
| 任务板 | 切换列表与看板，筛选状态、负责人和关键词。打开任务后可编辑说明、分派执行、手动推进或发起决策 |
| 任务详情 | 按执行时间选择轮次，查看工具记录、检查点、依赖、答复和验收历史。已通过验收的活动站点可直接打开 |
| 收件箱 | 处理发给自己的跨项目请求，查看负责的任务和活跃目标 |
| 执行记录 | 追踪每次分派、取消、中断和恢复，定位需要重验的站点 |
| 目标 | 关联已有任务，查看完成数，记录评审依据与下一步 |
| 知识库 | 编辑并查找复用方法、返回来源任务或归档条目 |

项目入口为 `/projects/{projectID}`。分享任务时使用 `/projects/{projectID}/tasks/{taskID}`。收件箱位于 `/inbox`。直接打开的链接优先于上次选择。

在同一浏览器标签页从首页重新登录，工作台会恢复这个账号在该项目上次主动打开的任务。标签页按账号和项目分别记录任务编号。重新打开时，管理服务再次核对项目权限和任务归属。任务失效时，选择返回任务板即可继续。关闭标签页后，可通过任务链接重新打开。

执行轨迹按各轮的起止时间绘制。区间长度表示从领取到提交结束记录或判定失联的时间，包含服务等待租约到期的时间。间隔表示前一轮结束到下一轮开始的时间，可能包括等待决策和等待执行端。点击时间段或下方的执行编号可以筛选关联事件，工作台会自动查找所选执行的活动。查看更早的执行或活动后，新的进展和已读取的历史会一起保留在当前任务详情中。

## 让目标定期复查

目标负责人填写验收标准后，可以在目标详情中选择复查间隔、首次时间和本地执行端。首次时间留空表示立即安排。使用 CLI 时，下面的命令按 1440 分钟的间隔复查。修改前先读取目标的最新版本。

```sh
cloudlet goals update "$GOAL" --project "$PROJECT" --expected-version "$VERSION" \
  --review-agent codex --review-minutes 1440
cloudlet goals get "$GOAL" --project "$PROJECT" --output json
cloudlet goals update "$GOAL" --project "$PROJECT" --expected-version "$CURRENT" --stop-reviews
```

MCP 的 update_goal 和管理 API 的 PATCH goals/{goalID} 接受 review_plan，其中 agent 为执行端名称，minutes 是 1 到 525600 的整数，next_at 是可选的首次复查时间。设置 stop_reviews 停止后续分派。

计划按数据库时间运行。到期后调度器在同一事务中创建并关联任务、排队、登记轮次和更新目标版本。任务保留本次验收标准、上一轮结果摘要和下一步。每次复查使用独立的任务和执行记录。服务停机期间错过多个周期时只补一次，之后仍按原计划计算。负责人必须保有项目写入权限。

上一轮等待答复、失败后待处理或仍有其他未完成工作时，计划等待该任务完成或关闭。暂停、达成、关闭目标或转交负责人时，计划停止，已有任务保留。目标详情显示最近一轮复查的状态。等待决策时，卡片显示问题标题。复查失败时，卡片保留执行端报告的原因。点击复查编号可打开来源任务。目标达成由成员根据证据评审。

计划负责人被移出项目或改为查看者时，系统在同一事务内停止计划，取消由该账号分派且尚未结束的复查执行。旧执行端失去提交权限。重新加入项目不会恢复旧队列。编辑目标并指定负责人后，由新负责人重新安排复查。历史任务与目标的关联保留，上一轮未结束时需要先处理该轮。目标详情的 review_task_ids 按轮次列出这些任务。

## 资源归属与释放

所有项目成员可查看任务资源。项目所有者在任务详情的资源页签登记用途。资源须已存在于本项目。登记保留来源任务，移交只改变当前归属。借用任务结束或归还时该借用结束，借用期间可以查看资源与用途。

| 资源 | 登记标识 | 结束时的处理 |
| --- | --- | --- |
| 应用容器 | 容器 ID | 声明临时使用时，只停止登记的那次执行。新执行和数据卷保留 |
| 浏览器 | 会话 ID | 声明临时使用时关闭会话。借用不延长浏览器自身的有效期限 |
| PostgreSQL | 项目绑定名称 | 记录绑定的验证时间。解除关联保留绑定和外部数据库 |
| 文件 | 站点版本 ID | 保留站点版本和归档。解除关联后按照原有版本过期策略清理 |

临时运行资源在所属任务完成、关闭、取消执行或执行失联且没有后续接手时，由调度器核对。仍有活跃借用时继续保留。回收前锁定归属，登记正在回收，确认实际运行状态后记录结果。平台重启会继续处理未完成的回收。重新启动过的容器记录为实际资源已变更。失联后新登记或新移交的资源不受先前执行影响。

自动发布的预览在上传后登记为任务文件。已完成或关闭的任务可以保留原验收记录涉及的文件。核对资源可检查容器实际状态、会话可用性、数据库绑定登记时间或站点归档是否仍可打开。数据库绑定的登记状态不代表外部数据库实时健康状态。

```sh
cloudlet tasks resources list "$TASK" --project "$PROJECT"
cloudlet tasks resources attach "$TASK" file "$VERSION_ID" --reason '保留验收文件' --project "$PROJECT"
cloudlet tasks resources manage "$RESOURCE" borrow --task "$BORROWER" \
  --reason '下一项任务需要复查' --expected-version "$VERSION" --project "$PROJECT"
```

管理 API 在项目路径下提供 GET task-resources、POST tasks/{taskID}/resources 和 POST task-resources/{resourceID}/actions。操作包括 borrow、return、transfer、retain、inspect 和 release。MCP 提供 list_task_resources、attach_task_resource 和 manage_task_resource。

## 从纠正记录建立对照评测

例如，接手人指出构建报告只写了版本号，缺少复查命令。项目所有者可以用同一份报告比较两条提示词。先打开有实际执行记录的来源任务，在活动中保存纠正内容，或使用已答复的请求。在资源页签确认对应的站点版本已登记。归档只包含一个 UTF-8 编码的 index.html，首页最大 2 MiB。

在验收页签选择新建评测，确认起始文件、纠正记录、共同要求和交付文件中必须包含的文本。提交后，执行端按[对照评测命令](agent-runner.md#运行对照评测)处理两项独立任务。

| 内容 | 原始组 | 纠正组 |
| --- | --- | --- |
| 共同要求 | 为构建档案补充复验方法 | 为构建档案补充复验方法 |
| 额外要求 | 无 | 给出 git rev-parse HEAD 命令，说明如何核对完整编号 |
| 验收条件 | 文件包含 git rev-parse HEAD | 文件包含 git rev-parse HEAD |

预期文本只交给验收程序。选中的纠正本身可能包含预期文本。两组禁止追加检查项、人工答复和其他提示。执行结束后，管理服务核对文件归属、起始摘要、实际输出摘要与指定文本。校验针对文件中的连续字节，区分大小写。可见性、样式和语义需要另行验证。

验收页签保留两组的执行轨迹、纠正来源、原件和输出下载。已评测文件会保留，避免历史结果失去依据。反复执行会增加归档占用。重跑创建新任务，不覆盖历史结果。预期文本缺失判为未通过，无法获得输出时没有得分。

管理 API 在项目路径下提供 POST 和 GET tasks/{taskID}/evaluations，以及 GET evaluations/{evaluationID}。对应 MCP 工具为 create_evaluation 和 get_evaluation。任务板单列对照评测。GET tasks 的 trial 参数为 true 时只列出评测任务，为 false 时只列出普通任务，省略则包含两者。CLI 通过 `cloudlet tasks list --trial --project "$PROJECT"` 查询评测任务。
