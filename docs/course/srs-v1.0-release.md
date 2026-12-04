# SRS v1.0 发布说明

本文记录课程需求基线的发布内容与操作步骤。发布对象为 SRS v1.0，包含需求规约、用例图、追溯矩阵 v1、分析模型包与变更记录。

## 发布内容

| 内容 | 位置 |
| --- | --- |
| 需求规约 | [第 3 课需求规约](lesson-03-srs.md) |
| 用例图 | [需求规约用例图](lesson-03-srs.md#用例图) |
| 追溯矩阵 v1 | [第 4 课需求追溯矩阵 v1](lesson-04-traceability.md) |
| 分析模型包 | [第 4 课分析模型包](lesson-04-analysis-models.md) |
| 模型源文件 | [models/README.md](../../models/README.md) |
| 变更记录 | 本文变更记录 |

## 变更记录

| 版本 | 日期 | 变更 |
| --- | --- | --- |
| 课前评审稿 | 2026-11-24 | 将 24 条用户故事整理为功能与非功能需求，补充用例图、场景和追溯关系。 |
| SRS v1.0 | 2026-12-03 | 建立课程基线，补充分析模型包与追溯矩阵 v1，确认 24 条需求可以追溯到模型元素。 |

## 标签

标签名为 `srs-v1.0`。标签不以 `v` 开头，避免触发 [.github/workflows/release.yml](../../.github/workflows/release.yml) 的软件发布流程。软件版本标签仍使用 `v` 开头的 SemVer。

## 发布步骤

在关联 PR 合并后，由维护者在 master 的最新提交上执行：

```sh
git checkout master
git pull --ff-only
git tag -a srs-v1.0 -m "SRS v1.0 课程基线"
git push origin srs-v1.0
gh release create srs-v1.0 --title "SRS v1.0" --notes-file docs/course/srs-v1.0-release.md --latest=false
```

发布后核对以下内容。

| 检查项 | 预期结果 |
| --- | --- |
| 标签指向 | `git rev-parse srs-v1.0^{commit}` 返回的提交属于 master |
| Release 标题 | `SRS v1.0` |
| Release 内容 | 包含本文的发布内容与变更记录 |
| 软件发布流程 | 未触发 Release 工作流 |
| Latest 标记 | SRS v1.0 未被标记为 Latest |
| 文档链接 | 规约、矩阵、模型与发布说明均可访问 |

## 说明

本标签只发布课程需求基线，不生成服务端二进制、CLI 二进制、容器镜像或 GHCR 包。软件版本发布仍按[交付与发布](../releases.md)执行。
