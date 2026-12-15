# 协作流程

默认分支为 master。任务记录、代码更改、检查结果与人工审查共同构成开发记录。

## Issue

创建 Issue 时填写问题报告、功能提案或工程任务表单。每个任务包含目标、实现范围和可以检查的验收条件。存在前置依赖时，写明关联编号。

新任务由 wendaining 负责分诊。分诊时确认目标、验收条件、类型、模块和优先级。负责人可以在分诊或领取时登记。每个任务可以指定一位或多位负责人，协作成员通过关联任务或 PR 参与。

| 标签 | 使用规则 |
| --- | --- |
| type:feature、type:bug、type:task、type:docs | 每个任务选择一个类型 |
| area:api、area:gateway、area:workers、area:durable-objects、area:containers、area:browser、area:cli、area:web、area:automation | 至少选择一个相关模块 |
| priority:p0、priority:p1、priority:p2 | 选择一个优先级，新任务默认为 p2 |
| status:triage | 正在确认范围与验收条件 |
| status:ready | 允许领取并交给 Agent 实施 |
| status:in-progress | 正在实施 |
| status:blocked | 已记录阻塞条件 |
| agent:assisted | PR 包含 Agent 参与的更改 |

同类 type、priority、status 标签互斥。添加新标签时，Issue coordination 移除同类旧标签。Issue 关闭后移除 status 标签。

维护者在 GitHub Issue 中登记前置依赖。Agent 只有在维护者明确授权具体关系变更后才可增删依赖。Agent 在领取前复查阻塞，确认关联 PR 合并后检查直接下游。状态更新和任务领取遵循 [Issue 协作 Skill](../.agents/skills/cloudlet-issue-workflow/SKILL.md)。

ready 和 in-progress 要求开放 Issue、一个 type、至少一个 area 和一个 priority。Issue coordination 检查这些元数据。

## 分支与提交

分支使用 feature/编号-简述。相关的实现、缺陷修复、测试和文档可以共用一个 PR。需要独立审查、分开发布或先验证前置实现时，可以拆分 PR。

每次提交只处理一个目的。

提交信息与 PR 标题建议使用 Conventional Commits。提交信息通过 commitlint 检查，header 最多 100 个字符。

## PR

PR 模板建议提供关联任务、最终更改、实际验证结果、风险与限制。有 Agent 参与时建议填写 Agent 记录。

独立 PR 和堆叠中的第一层指向 master。后续每层指向本仓库上一层开放 PR 的来源分支。每个目标分支只能对应一个开放的父 PR，整条分支链必须到达 master。子 PR 正文单独一行填写 Closes #编号，关联一个任务，负责人须与任务一致。GitHub 在目标分支为默认分支时处理关闭关键词，其他层由 PR policy 读取正文中的任务编号并核对本仓库的 Issue。

允许在前置 PR 的分支上验证并开发依赖该实现的下游任务，保留 Issue 依赖。交接记录写明父 PR、已验证的提交与命令。父分支更新后，重新验证受影响的部分。

逐层交付时，从目标为 master 的一层开始合并。确认下一层的目标分支、差异和检查结果。GitHub 自动调整目标后需要复查关联任务。若关闭关键词尚未生效，在 PR 正文补充已合并的父提交并重新核对关联。

集中交付时，先建立面向 master 的集成 PR。相关任务可以在集成分支分次提交，在本地逐项检查后集中推送。已有子 PR 时，维护者可以把检查通过的子 PR 合入集成分支。合并前核实提交、目标和未解决的意见，合并后检查实际差异，记录原 PR、负责人和验证结果。原 Issue 在集成期间保持开放。

集成 PR 正文用单独一行 Closes #编号 标记主任务。已验证的子任务分别写入 Fixes #编号。PR policy 检查所有关联任务的类型、范围、优先级和状态，按主任务核对集成负责人。子任务保留原负责人。进入 master 前重新检查累积变更和完整验收结果。合并后逐项核实 Issue 是否已完成，再复查下游依赖。

PR policy 检查 PR 标题、关联任务、负责人、类型、模块、优先级和状态。检查不通过时维护者需要修正 PR 或关联任务。关联 Issue 的状态变化不会触发 PR policy。已有 PR 的任务出现阻塞时，负责人应通知审查者，并在合并前复核任务状态。需要刷新检查结果时重新运行 PR policy。

代码审查者检查行为、边界、测试证据和文档。进入 master 前需要至少一位其他协作者批准。

仓库仅允许 merge commit，关闭 squash merge 与 rebase merge。

CODEOWNERS 将默认审查责任交给 wendaining。由 wendaining 提交的更改向其他协作者请求审查。仓库规则接受其他有权限成员的批准。

## 自动化

| Workflow | 触发与职责 |
| --- | --- |
| CI | master 更新、PR 创建、重新打开或推送新提交时，按改动范围执行检查 |
| Issue coordination | 维护标签与分诊，也可手动复查指定 Issue 的标签与前置依赖 |
| Agent handoff | 手动选择 ready 或 in-progress 的 Issue，生成 Agent 任务资料 |
| Delivery | 由 Release 调用，发布版本对应的容器镜像 |
| Release | 版本标签触发完整验证，发布镜像、二进制文件和校验和 |

草稿转为待审查时，PR policy 重新核对任务和负责人，保留同一次提交的构建和测试结果。CI 检查使用只读权限。Issue 自动化只修改 Issue 元数据。镜像与版本发布任务分别获得所需的 packages 与 contents 写入权限。Actions 固定为完整 commit，Dependabot 每周提出依赖更新。

没有 Agent 会话时，可在 Actions 的 Issue coordination 中选择 Run workflow，填写待复查的 Issue 编号。该入口使用只读权限，运行摘要列出当前状态、标签问题和未完成的前置依赖。任务范围、验收条件和人工阻塞需要结合 Issue 记录确认。

依赖更新 PR 遵循相同审查要求。Dependabot 自动创建的更新 PR 不要求关联任务；其他依赖更新由维护者按实际情况建立工程任务，再将 PR 关联到任务。

## 退役旧版 Agent 就绪标签

维护者在合并 #224 前通知协调人员和 Agent 暂停自主领取，直到完成旧任务回退。合并后先确认旧标签仍存在，再用下面的只读查询生成并保存迁移清单。旧标签已删除时，以保存的清单继续核对。

```sh
gh api repos/wendaining/cloudlet/labels/agent%3Aready --jq .name &&
  gh api --paginate 'repos/wendaining/cloudlet/issues?state=open&labels=status%3Aready&per_page=100' \
    --jq '.[] | select(.pull_request == null and all(.labels[]; .name != "agent:ready")) | .html_url'
```

1. 逐项核对清单。只将当前开放、标记为 `status:ready` 且缺少旧 `agent:ready` 的 Issue 改为 `status:triage`。运行 `node scripts/github.mjs issue-status 编号 ready triage`，由命令复读确认结果。若任务已有开放 PR、正在实施或状态已发生变化，由负责人先核对实际情况。旧标签仍在的任务保留当前状态。
2. 对回退的 Issue 手动运行 Issue coordination，检查报告中的标签和前置。维护者核对范围、验收条件和其他阻塞。完成回退前不恢复自主领取，也不将已回退项重新标记为 ready。
3. 按清单核对回退结果，确认例外已处理后，由维护者在仓库标签页面删除 `agent:ready`，并确认标签已消失。此后可恢复自主领取。完成复查且符合新规则的任务由维护者设为 `status:ready`。

## 维护仓库设置

维护者修改 .github/labels.json 或 .github/maintainers.json 后执行：

```sh
make repo-sync
```

该命令使用当前 GitHub 身份同步标签和仓库合并设置，需要仓库管理权限。现有标签会更新，配置之外的标签保留。

默认分支的 Pull Request、审查、CI、分支保护和允许的合并方式统一在 [Repository Rules](https://github.com/wendaining/cloudlet/rules) 中维护。当前仅允许 merge commit，`make repo-sync` 不修改规则集。
