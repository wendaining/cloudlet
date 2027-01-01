# 设计评审与需求变更记录

Taskboard 让一项工作可以分多轮执行。以构建报告为例，核对后端版本的进程中断后，负责人仍能答复标题问题。接手的执行端读到上次检查点。只有清单通过人工验收、标题确定后，发布任务才可领取。

## 设计评审单

| 评审对象 | 日期与审查人 | 核对内容 | 结果与原始记录 |
| --- | --- | --- | --- |
| [需求规约与分析模型](lesson-04-analysis-models.md) | 2026 年 12 月 4 日，Mavscholangki、xswt442-cmd | [评审意见](https://github.com/wendaining/cloudlet/pull/310#pullrequestreview-6182023569)涉及用例编号、部署与激活的责任、对象迁移的模型范围。 | [7703a7a](https://github.com/wendaining/cloudlet/commit/7703a7acfc705c6120e10b5529e1536bd56271eb) 补充顺序图标题，明确首次发布和后续激活时点，注明 NFR-04 的类级覆盖。[审查通过](https://github.com/wendaining/cloudlet/pull/310#pullrequestreview-6182853062)。 |
| [概要设计](lesson-06-design.md)和 [5 条 ADR](../adr/README.md) | 2026 年 12 月 25 日，Mavscholangki | [#394](https://github.com/wendaining/cloudlet/issues/394) 涉及管理接口、项目与任务数据、分派事务和版本冲突。 | [PR #395 审查通过](https://github.com/wendaining/cloudlet/pull/395#pullrequestreview-6503952733)，已合并。 |
| [详细设计、部署图与测试计划](lesson-07-design.md) | 2026 年 12 月 25 日，Mavscholangki | [#396](https://github.com/wendaining/cloudlet/issues/396) 涉及首次发布、候选版本、扩缩容与控制器恢复。 | [PR #397 审查通过](https://github.com/wendaining/cloudlet/pull/397#pullrequestreview-6503950272)，已合并。 |

日期按北京时间记录。表内结论取自 GitHub 工程审查。课程评审签字由[概要设计的签字栏](lesson-06-design.md#评审签字)记录，目前待签。

## Taskboard 需求变更

[SRS v1.0](https://github.com/wendaining/cloudlet/releases/tag/srs-v1.0) 规定了运行资源、项目权限和公开访问等能力。任务协作沿用项目权限和交付环境，新增任务、执行轮次、人工答复与验收记录。原有 24 条需求见[实现与测试索引](traceability.md)。

| 申请与范围 | 审查、合并与关闭 | 用户可观察的结果 |
| --- | --- | --- |
| [#339 任务协作](https://github.com/wendaining/cloudlet/issues/339)、[#341 中断接手](https://github.com/wendaining/cloudlet/issues/341) | [#337](https://github.com/wendaining/cloudlet/pull/337)、[#343](https://github.com/wendaining/cloudlet/pull/343) 已合并，对应 Issue 均已完成。后续工作台交付见下行。 | 负责人可以查看依赖和答复。执行端失联后，下一轮读取进度。 |
| [#357 验收范围](https://github.com/wendaining/cloudlet/issues/357)、[#359 长程任务工作台](https://github.com/wendaining/cloudlet/issues/359) | xswt442-cmd 于 2026 年 12 月 15 日[批准 #360](https://github.com/wendaining/cloudlet/pull/360#pullrequestreview-6353333807)。PR 已合并，两个 Issue 均已完成。 | 任务详情保留中断、决定和交付依据。发布版本发生变化后，原验收记录提示重验。 |
| [#415 批量分派](https://github.com/wendaining/cloudlet/issues/415)、[#417 查看验收首页](https://github.com/wendaining/cloudlet/issues/417) | xswt442-cmd 于 2026 年 12 月 29 日[批准 #416](https://github.com/wendaining/cloudlet/pull/416#pullrequestreview-6546182245)。PR 已合并，两个 Issue 均已完成。 | 多个执行端按依赖领取工作。清单退回时保留独立任务的结果。项目成员可以打开验收当时的首页。 |

课程基线的变更批准由课程评审另行确认。[实际运行范围](../roadmap.md#课程基线)与工程合并记录分别保留。

## 构建报告的验收路径

[任务组文件](../build-report.json)定义 6 项任务与 5 条依赖。[操作步骤](../demo.md#多个执行端交付构建报告)说明如何配置执行端、验收程序与站点。

```mermaid
flowchart LR
    S[后端模块与 Go 版本] --> M[汇总清单并由负责人验收]
    W[前端依赖] --> M
    R[源代码提交编号] --> M
    M --> P[发布报告并核对首页]
    T[负责人选择标题] --> P
```

| 需要回答的问题 | 实现与提交 | 测试入口 |
| --- | --- | --- |
| 有一条依赖无效时，组内会留下部分任务吗？ | [事务创建任务组](../../internal/workboard/plans.go)，[4ef90ad](https://github.com/wendaining/cloudlet/commit/4ef90ad2b92d8011b6964dafba586dff4f1e6af4) | [TestWorkPlanRollback](../../internal/controlplane/work_plans_integration_test.go) |
| 两个执行端都想接手，谁可以提交结果？ | [领取与续约](../../internal/workboard/runs.go)、[失联恢复](../../internal/workboard/scheduler.go)，[c45649b](https://github.com/wendaining/cloudlet/commit/c45649b5113b1b4bb848a5dcedfab23e0b640986) | [TestWorkRunHandoff](../../internal/controlplane/work_runs_integration_test.go) |
| 怎样避免发布一份已过期的清单？ | [人工验收时核对输入版本](../../internal/workboard/plan_review.go)，[97f0c5a](https://github.com/wendaining/cloudlet/commit/97f0c5a623c1d22708525f24abc66933ad8ed2d8) | [TestWorkPlanDependencyHandoff、TestWorkPlanReview](../../internal/controlplane/work_plan_http_integration_test.go) |
| 当前域名换了版本，还能看到当时的页面吗？ | [读取验收时的归档并核对首页摘要](../../internal/workboard/checks.go)，[f177d88](https://github.com/wendaining/cloudlet/commit/f177d886bb584a84fbb7db59a504341687b8c569) | [TestWorkCheckPage](../../internal/controlplane/work_check_page_integration_test.go)、[站点重验](../../tests/e2e/workboard.spec.mjs) |

## 缺陷跟踪

[并发退出登录问题 #344](https://github.com/wendaining/cloudlet/issues/344) 涉及一个权限边界。用户退出时，已经发出的读取请求可能仍在处理。检查方法是让该请求在退出后结束，再用旧会话读取项目。[PR #346](https://github.com/wendaining/cloudlet/pull/346) 包含[会话处理](../../internal/controlplane/sessions.go)和[回归测试 TestLogoutDuringProjectRead](../../internal/controlplane/session_concurrency_integration_test.go)。
