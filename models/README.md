# 分析模型源文件

本目录保存第 4 课分析模型。模型根据[需求规约](../docs/course/lesson-03-srs.md)和[追溯矩阵 v1](../docs/course/lesson-04-traceability.md)编写，覆盖类图、状态图与顺序图。源文件使用 Mermaid 文本格式，修改后可以直接重新生成图。

## 模型清单

| 文件 | 类型 | 覆盖内容 |
| --- | --- | --- |
| [class-model.mmd](class-model.mmd) | 类图 | 23 个分析类，覆盖项目、成员、Worker、部署、DO、容器、数据卷、浏览器会话、操作、路由、容量与 Webhook |
| [state-worker-deployment.mmd](state-worker-deployment.mmd) | 状态图 | Worker 部署从接收到激活、失败、排空与控制器恢复 |
| [state-container-execution.mmd](state-container-execution.mmd) | 状态图 | 容器执行从容量预留到运行、停止、清理、取消与异常退出恢复 |
| [state-browser-session.mmd](state-browser-session.mmd) | 状态图 | 浏览器会话从创建到导航、截图、关闭与到期回收 |
| [state-operation.mmd](state-operation.mmd) | 状态图 | 操作记录从接收到成功或失败的阶段推进 |
| [seq-uc01-login.mmd](seq-uc01-login.mmd) | 顺序图 | UC-01 登录并保持会话 |
| [seq-uc02-members.mmd](seq-uc02-members.mmd) | 顺序图 | UC-02 管理项目成员 |
| [seq-uc03-resource-status.mmd](seq-uc03-resource-status.mmd) | 顺序图 | UC-03 查询项目资源状态 |
| [seq-uc04-worker-publish.mmd](seq-uc04-worker-publish.mmd) | 顺序图 | UC-04 部署 Worker |
| [seq-uc05-worker-activate.mmd](seq-uc05-worker-activate.mmd) | 顺序图 | UC-05 激活 Worker 版本 |
| [seq-uc06-worker-failure.mmd](seq-uc06-worker-failure.mmd) | 顺序图 | UC-06 失败发布保留原版本 |
| [seq-uc07-gateway-route.mmd](seq-uc07-gateway-route.mmd) | 顺序图 | UC-07 从域名访问应用 |
| [seq-uc08-durable-object.mmd](seq-uc08-durable-object.mmd) | 顺序图 | UC-08 读写 DO 状态 |
| [seq-uc09-durable-object-concurrency.mmd](seq-uc09-durable-object-concurrency.mmd) | 顺序图 | UC-09 并发更新 DO |
| [seq-uc10-container-start.mmd](seq-uc10-container-start.mmd) | 顺序图 | UC-10 启动容器 |
| [seq-uc11-container-volume.mmd](seq-uc11-container-volume.mmd) | 顺序图 | UC-11 使用容器数据卷 |
| [seq-uc12-container-stop.mmd](seq-uc12-container-stop.mmd) | 顺序图 | UC-12 停止或删除容器 |
| [seq-uc13-browser-session.mmd](seq-uc13-browser-session.mmd) | 顺序图 | UC-13 创建浏览器会话并导航 |
| [seq-uc14-browser-screenshot.mmd](seq-uc14-browser-screenshot.mmd) | 顺序图 | UC-14 下载截图 |
| [seq-uc15-browser-close.mmd](seq-uc15-browser-close.mmd) | 顺序图 | UC-15 关闭浏览器会话 |
| [seq-uc16-cli-query.mmd](seq-uc16-cli-query.mmd) | 顺序图 | UC-16 查询 CLI 操作结果 |
| [seq-uc17-mcp.mmd](seq-uc17-mcp.mmd) | 顺序图 | UC-17 通过 MCP 操作资源 |
| [seq-uc23-webhook.mmd](seq-uc23-webhook.mmd) | 顺序图 | UC-23 接收失败通知 |
| [seq-uc24-dashboard.mmd](seq-uc24-dashboard.mmd) | 顺序图 | UC-24 查看版本与实际状态 |

## 执行端压测

[上下文类图](class-agent-context.mmd)描述一次交接的输入、工具调用、任务详情和检查结果。每个轮次保存独立的任务快照。执行端从快照中读取最近活动和最新检查点，按场景统计回放结果。

## 约定

类名与成员使用英文标识符，图内显示中文名称。状态图的状态标识使用英文，显示名称使用中文。顺序图每张只对应一个用例，参与者按管理界面、管理 API、存储、执行运行时和外部调用方分层排列。

模型停留在分析层。类只记录职责、关键属性和关系，不记录数据库字段、实现签名与框架类型。状态图记录对象生命周期与失败路径，不展开实现细节。顺序图记录一次交互的参与者、消息顺序和关键返回结果，不展开内部函数调用。

## 重新生成

使用 Mermaid CLI 生成 SVG 或 PNG：

```sh
npx @mermaid-js/mermaid-cli -i models/class-model.mmd -o /tmp/class-model.svg
npx @mermaid-js/mermaid-cli -i models/seq-uc04-worker-publish.mmd -o /tmp/seq-uc04.svg
```

也可以直接在支持 Mermaid 的编辑器中打开源文件预览。

## 追溯

需求、用例与模型元素的对应关系见[追溯矩阵 v1](../docs/course/lesson-04-traceability.md)。模型说明与互查要点见[第 4 课分析模型包](../docs/course/lesson-04-analysis-models.md)。
