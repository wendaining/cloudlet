# AI 使用报告

团队使用 Codex 辅助整理需求、编写 Mermaid 模型、实现功能和执行测试。成员在[第 5 课个人记录](lesson-05-reflections/README.md)中说明各自的使用环节。下表列出可以复查的产出、人工核对方式和最终改动。

## 审核与修改

| 环节 | AI 参与的工作 | 人工审核与修改 | 可核对的结果 |
| --- | --- | --- | --- |
| 需求与建模 | [PR #310 的 Agent 记录](https://github.com/wendaining/cloudlet/pull/310)说明 Agent 协助整理需求、编写模型和追溯矩阵。 | Mavscholangki 对照 UC-04 与 UC-05 检查首次发布和后续升级的切换时点，提出[具体评审意见](https://github.com/wendaining/cloudlet/pull/310#pullrequestreview-6182023569)。 | [提交 7703a7a](https://github.com/wendaining/cloudlet/commit/7703a7acfc705c6120e10b5529e1536bd56271eb) 区分首次自动激活和后续显式激活，给 19 张顺序图补充用例编号。 |
| 容器日志 | [PR #300](https://github.com/wendaining/cloudlet/pull/300) 记录 Agent 参与 Docker 日志跟随、服务端事件接口和测试。 | 该 PR 的实施记录包含输出顺序的审查与调整。xswt442-cmd [复核代码差异和真实 Docker 测试](https://github.com/wendaining/cloudlet/pull/300#pullrequestreview-6126917563)，检查日志顺序、连接释放与终止事件。 | [提交 2931ad4](https://github.com/wendaining/cloudlet/commit/2931ad47c054f59a66341982ca4eb32d41394548) 使用同一个通道顺序传递记录与读取结果，增加末条日志先于结束事件的断言。 |
| Browser Run 验收 | 孟希孟使用 Codex 协助编写集成测试，讨论浏览器会话关闭时的资源释放。 | [个人记录](lesson-05-reflections/孟希孟.md)指出查询接口也会触发清理。验收时先等待数据库状态变化，再检查实际容器和项目容量，最后调用接口。 | [PR #217](https://github.com/wendaining/cloudlet/pull/217) 和[到期回收测试](../../internal/database/browser_cleanup_integration_test.go)记录了 15 秒期限与无管理请求期间的观察步骤。 |
| Taskboard | [PR #416](https://github.com/wendaining/cloudlet/pull/416) 记录 Agent 参与任务调度、工作台、执行端和自动验证。 | [工程审查](https://github.com/wendaining/cloudlet/pull/416#pullrequestreview-6546182245)记录了 xswt442-cmd 的批准。PR 内浏览器选择答复、提交验收均由自动化程序执行。 | [任务组的人工验收规则](../../internal/workboard/plan_review.go)要求负责人做出决定。输入变化后，原验收请求需要退回重新处理。 |

## 双机任务与子 Agent

[Issue #423](https://github.com/wendaining/cloudlet/issues/423) 的实现与文档使用 Codex 辅助。需求范围、团队认领方式、同一父任务内的通信、主 Agent 审查与合并规则由使用者确认。Mac 上的 Codex 与 Linux 上通过 Magpie 接入的 DeepSeek 分别生成演示页面。实际执行过程由执行端记录，验收使用真实 Git、Docker、Chromium 和计票服务。具体时间和结果见[双机协作验收](test-report.md#双机协作验收)。

## 如何复核一处模型变更

从 [FR-04 和 FR-05](lesson-03-srs.md#功能需求)出发，假定版本 A 正在服务，B 已经就绪。评审人关心的是开发者尚未激活 B 时，访问者看到哪个版本。

[UC-04](../../models/seq-uc04-worker-publish.mmd) 说明首次发布自动激活。[UC-05](../../models/seq-uc05-worker-activate.mmd) 说明后续升级时显式激活以及如何处理重复请求。[激活实现](../../internal/workerpublish/activation.go)按部署编号查找原操作。运行[发布测试](../../internal/workerpublish/service_integration_test.go)可以逐次核对同一域名的正文、操作编号与路由版本。具体命令见[测试报告](test-report.md)。

## 证据范围

自动测试能验证权限、状态和实际响应。界面是否便于阅读、交付物是否满足业务目的，需要使用者判断。工程审查、课程签字和真实用户访谈分别以各自的记录为准。本次课程文档汇编由 Codex 辅助完成，审查结论以关联 PR 的实际记录为准。
