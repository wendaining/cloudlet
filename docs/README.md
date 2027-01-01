# 文档索引

项目设计、开发操作与课程交付物均从本文进入。仓库首页也提供课程交付物、版本与 CI 入口。

## 项目设计

| 文档 | 内容 |
| --- | --- |
| [现场演示](demo.md) | 在十二分钟内展示中断接手、人工答复、真实交付、重验与对照实验 |
| [产品范围与验证依据](roadmap.md) | 用户场景、需求变更、使用边界，以及从需求到代码与测试的对应关系 |
| [任务协作](workboard.md) | 任务交接、收件箱、目标、知识库和 Agent 工具 |
| [本地执行端](agent-runner.md) | 连接 Codex、分派任务、处理中断和独立验收 |
| [功能演化](evolution.md) | 检索 Git 历史、在隔离容器中验证提交、查看阶段和提交之间的关系 |
| [架构概览](architecture.md) | 当前能力、模块边界、接口与运行边界 |
| [平台资源与部署设计](platform-design.md) | 资源身份、项目权限、不可变部署与恢复规则 |
| [执行环境设计](runtime-design.md) | Workers、Durable Objects、Containers 与 Browser Run |
| [技术栈](technology-stack.md) | 后端、前端、数据库、接口与测试工具 |
| [架构决策记录](adr/README.md) | 架构选型、理由与备选方案 |

## 开发与交付

| 文档 | 内容 |
| --- | --- |
| [开发环境](development.md) | 本机依赖、数据库连接与服务器部署 |
| [Worker 发布](workers.md) | 首发配置、共享管理 API、版本查询与实际验收 |
| [容器生命周期与公开访问](containers.md) | 容器配置、创建、停止、再次启动、删除、可写数据卷、就绪路由与失败清理 |
| [CLI 操作查询](cli.md) | Operation 查询命令与稳定退出码 |
| [实施清单](development-deployment-checklist.md) | 本地开发与部署的命令、任务和验收条件 |
| [测试与验收](testing.md) | 检查范围、真实依赖与业务验收 |
| [执行端上下文与 GC 压测](context-stress.md) | 批量采集轨迹、回放交接信息、比较两个版本的耗时和内存开销 |
| [交付与发布](releases.md) | CI、镜像、版本发布及使用方式 |

## 协作流程

| 文档 | 内容 |
| --- | --- |
| [协作流程](workflow.md) | Issue、标签、负责人、提交与 PR |
| [Agent 工作流程](agents.md) | 任务交接、执行证据与人工审查 |

## 课程交付物

[课程需求与代码索引](course/traceability.md)覆盖 24 条用户故事。Taskboard 的[设计评审与变更记录](course/reviews.md)、[测试报告](course/test-report.md)和 [AI 使用报告](course/ai-usage.md)提供实现与复验依据。

下表保留各课交付时的内容。后续长程任务方向见[当前范围](roadmap.md#课程基线)，演示过程和样本见[现场记录](demo.md#一次实际运行)。

| 文档 | 内容 |
| --- | --- |
| [第 1 课需求调研与选题](course/lesson-01-requirements-research.md) | 项目定位、调研计划、现有依据与待验证内容 |
| [第 2 课用户故事与验收标准](course/lesson-02-user-stories.md) | 三类角色、交付批次、24 条用户故事与 Given、When、Then 验收标准 |
| [第 3 课需求规约](course/lesson-03-srs.md) | 功能、非功能需求、用例图和核心场景 |
| [第 3 课需求追溯矩阵 v0](course/lesson-03-traceability.md) | 需求 ID、用例、Issue 和调研依据 |
| [第 3 课课堂讲解提纲](course/lesson-03-presentation.md) | 8 分钟讲解安排和评审问题 |
| [第 4 课分析模型包](course/lesson-04-analysis-models.md) | 类图、状态图、顺序图与互查要点 |
| [第 4 课需求追溯矩阵 v1](course/lesson-04-traceability.md) | 需求 ID、用例、用户故事、模型元素和调研依据 |
| [第 5 课课后作业](course/lesson-05-reflections/README.md) | 各成员对需求分析、建模与 AI 使用的个人总结 |
| [第 6 课概要设计规约](course/lesson-06-design.md) | 系统架构、数据库 ER 图、API 契约、并发冲突与评审签字 |
| [SRS v1.0 发布说明](course/srs-v1.0-release.md) | 课程基线内容、变更记录、标签与发布步骤 |
| [第 7 课详细设计与迭代计划](course/lesson-07-design.md) | Worker 发布主线模块的职责、输入输出与算法思路，两个可演示里程碑，部署图与测试计划 |
