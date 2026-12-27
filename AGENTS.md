# Sub2API 协作约定

从 [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) 原版维护自己的 fork。Kedaya 仅作为发版流程的参考。接手时先读 [项目现状](PROJECT.md)，涉及发版再读 [发版指南](发版指南.md) 和 [Start Release](.github/workflows/start-release.yml)。查看 [变更记录](CHANGELOG.md) 了解自己的版本历史。

## 接手前先确认目录

1. 检查当前目录是否有 `.git`、`backend/go.mod`、`frontend/package.json` 和 `.github/workflows/release.yml`。只有交接文件时，按 [项目现状](PROJECT.md) 的首次接入步骤处理。不要在这个目录直接 `git init`，否则会丢失与上游的历史关系。
2. 有源码后，运行 `git rev-parse --show-toplevel` 和 `git status --short --branch`。核对 `origin` 指向项目所有者的 fork、`upstream` 指向 Wei-Shaw 原版。不要把远程地址中可能包含的凭据粘贴到对话或文档里。
3. 先看目标目录已有约定、相关代码和测试，再按当前任务修改。保留用户未提交的改动。Sub2API 的所有分支都直接在 `sub2api-source` 源码工作目录中创建和切换（`git checkout -b ...`），不要新建 `sub2api-wt-*` worktree 或额外目录；多个 AI 同时工作时通过切换分支协作，避免相互覆盖。

## 日常开发

- 从自己仓库的最新 `main` 建分支，例如 `feat/usage-export`、`fix/billing-rounding`；分支统一创建在 `sub2api-source` 目录内，不要使用 `git worktree add` 创建额外目录。PR 的目标仓库选自己的 fork，GitHub 的默认目标有时会是上游。
- 一次 PR 处理一项可独立验证的改动。描述原行为、新行为、验证结果，以及对旧配置、数据库或接口的影响。影响用户的功能和修复记入 `CHANGELOG.md` 的「未发布」。
- 普通功能 PR 保留现有 `VERSION`。发版时才一起准备版本号和该版说明。更新上游单独开 PR，检查版本、迁移顺序、自定义工作流、更新仓库与镜像地址是否被覆盖。
- 使用 Go Modules 和 pnpm。优先参照当前分支的 `backend/go.mod`、锁文件、Makefile 和 CI。修改 Ent schema 后运行 `make -C backend generate` 并检查生成文件。数据库结构变更用新增迁移，说明旧版本能否回退。

## 如何验证

以下命令从源码根目录执行，按改动范围选择。首次准备前端依赖用 `pnpm --dir frontend install --frozen-lockfile`。

| 改动 | 建议验证 |
| --- | --- |
| 后端业务逻辑 | 先跑相关 Go 包的测试，再运行 `make -C backend test-unit` |
| 数据库、缓存、跨服务逻辑 | 使用隔离测试环境运行 `make -C backend test-integration`，确认所需依赖可用 |
| 前端 | `make test-frontend`，再补测改动页面和受影响的交互 |
| 发布流程 | 对修改的 YAML 运行 actionlint。原版发布脚本按 `.github/release-tools/README.md` 在 Linux 验证，再按发版指南试跑 |
| 计费、余额、权限 | 用测试数据验证失败和重复请求、跨用户隔离、金额精度及记录一致性，按实际改动取舍 |

交付时列出实际运行的检查、失败或跳过的原因、尚未验证的部分。把本地模拟、GitHub 构建、正式发布和生产部署的状态分开报告。

## 操作范围

- 以用户当前任务和已有授权为准。日常编码、测试、准备 PR 与正式发布、生产部署是不同操作。执行合并前确认 `AUTO_RELEASE` 的实际值以及这次合并是否会自动发布。
- 未获相应授权时，保留可审阅的改动，不推送发布标签、不改生产配置或数据。已有明确授权的步骤无需重复询问。
- 仅使用示例配置和测试账户。不要提交真实密钥、生产日志、用户数据、数据库备份或个人目录路径。对外发布的说明也遵守这一点。
- 正式发布后，核对 **Release** 的构建结果、GitHub Release 和 GHCR 镜像。仅看到 **Start Release** 成功时，报告「已发起」并继续核对。

## 交接

记录任务目标、分支或 PR、已验证的提交、剩余问题和下一步。仓库位置、部署方式或工作流发生变化时同步更新 `PROJECT.md`。原版默认忽略 `AGENTS.md`，首次将本文件纳入版本控制的方法见 [项目现状](PROJECT.md)。
