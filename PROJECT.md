# Sub2API 项目交接

项目目标是从 [Wei-Shaw/sub2api 原版](https://github.com/Wei-Shaw/sub2api) 建立独立维护的 API 网关，保留同步上游修复的能力。计划通过 PR、自动测试和版本发布支持商业运营。当前优先把自己的仓库、镜像和更新流程跑通。具体收费方案、支付渠道和其他产品功能尚未确定。

## 当前状态

初始记录日期为 2026-12-25。接手时以实际文件、Git 历史和 GitHub 运行记录为准。

| 项目 | 已知状态 |
| --- | --- |
| 参考源码 | [上游提交 7c874acaf](https://github.com/Wei-Shaw/sub2api/tree/7c874acaf2f58dda0652ede6d23d3a707f2a5554)，当时 VERSION 为 `0.2.32`。用于核对工作流，尚未选定首次发布的提交 |
| 当前目录 | 已有 [AI 协作约定](AGENTS.md)、[发版指南](发版指南.md)、[变更记录](CHANGELOG.md)、本文件和 [启动工作流](.github/workflows/start-release.yml)。初次交接时无 Git 仓库和应用源码 |
| 自有 fork | 仓库地址和 GitHub 所有者待核实。默认分支按 `main` 设计 |
| 发布进度 | 启动工作流已做本地验证。自有仓库的 Actions、试跑、GHCR 权限和 `AUTO_RELEASE` 状态待核实 |
| 产品版本与部署 | 尚无本 fork 的发布记录。示例版本 `1.0.0` 和示例账号 `myname` 仅用于说明。未记录生产部署 |

## 首次接入原版

1. 先查找已有的自有 fork。若需要新建，使用 [原版 Fork 页面](https://github.com/Wei-Shaw/sub2api/fork)。确认来源、所属账号及目标仓库，再进行远程操作。
2. 当前目录已有文件。可将自己的 fork 克隆到同级空目录，例如 `sub2api-source`，保留交接文件原件。若已有本地源码，直接核对仓库和工作区后使用。以下命令中的 `OWNER` 与 `REPO` 要换成真实值，从计划放置源码的父目录开始。

   ```bash
   git clone https://github.com/OWNER/REPO.git sub2api-source
   cd sub2api-source
   git remote add upstream https://github.com/Wei-Shaw/sub2api.git
   git switch -c chore/release-setup
   ```

3. 将四个 Markdown 文件放在源码根目录，将 `start-release.yml` 放入 `.github/workflows/`。同名文件先比较再合并。保留原版的 `release.yml`、`backend-ci.yml`、`security-scan.yml` 和 `.github/release-tools/`。
4. 在参考提交中，根目录 `.gitignore` 包含 `AGENTS.md`。如果要让其他开发者克隆时也收到本文件，先检查它只包含可共享内容，再单独加入。其余文件照常暂存。

   ```bash
   git add -f -- AGENTS.md
   git add -- PROJECT.md CHANGELOG.md 发版指南.md .github/workflows/start-release.yml
   git diff --cached --stat
   git diff --cached --check
   ```

5. 将准备分支的 PR 提到自己的 `main`。在自己的 GitHub 仓库启用 Actions，按 [发版指南](发版指南.md) 先做试跑。首次成功后在本页补记实际仓库、基线提交、试跑链接和镜像路径，不写凭据。

## 源码导览

以下路径在接入原版源码后可用。后续若上游结构变化，以目标分支为准。

| 要找的内容 | 从这里开始 |
| --- | --- |
| 入口与版本 | `backend/cmd/server/`，其中 `VERSION` 存放不带 v 的版本号 |
| API 路由与业务 | Go、Gin。先看 `backend/internal/server/` 和 `handler/`，再沿调用进入 `service/`、`repository/`。这些目录都位于 `backend/internal/` 下 |
| 数据与缓存 | PostgreSQL、Redis。Ent 模型在 `backend/ent/`，SQL 迁移在 `backend/migrations/` |
| 前端 | Vue 3、TypeScript、pnpm。页面在 `frontend/src/views/`，请求在 `frontend/src/api/`，另有 `components/`、`stores/` 和 `i18n/` |
| 构建与发布 | `.github/workflows/`、`.github/release-tools/`、`.goreleaser.yaml`。原版负责构建制品，新增入口负责检查提交、创建标签和调用发布 |
| 安装和升级 | `backend/internal/service/update_service.go`、`deploy/install.sh`、`deploy/docker-deploy.sh` 和实际使用的 Compose 文件。按发版指南逐项核对下载来源 |

## 开发和发布的分工

日常功能通过独立分支和 PR 合入自己的 `main`。同步上游时用 `git fetch --no-tags upstream` 获取历史，在独立分支比较并合并所需改动，保留自己的版本和更新来源。不要把上游标签批量推送到自己的仓库。

| 文件 | 用途 |
| --- | --- |
| `CHANGELOG.md` | 记录本 fork 的未发布改动和已发布历史，供维护者查阅 |
| `backend/cmd/server/VERSION` | 记录当前源码的版本，原版发布工具会校验它和标签是否一致 |
| `.github/release-notes/vX.Y.Z.md` | 单个版本的公开说明。自动发版要求在同一次 main 提交中新增它并提高 VERSION |

若 `AUTO_RELEASE=true`，符合条件的发版 PR 合并后可能直接发布。首次验证建议保留手动模式。发布成功后记录标签、制品、镜像和迁移要求。上线另行根据部署环境安排。

## 已有原版实例如何切换到自己的镜像

同一套部署、同一个 PostgreSQL 库且数据兼容时，通常可保留用户、余额、API Key 和用量记录，只更新应用镜像。业务数据留在部署环境中，GitHub fork 和镜像仓库只保存代码与制品。不要将生产数据或密钥提交到 Git。

| 场景 | 如何处理 |
| --- | --- |
| 仅调整前端或兼容的业务逻辑，数据库版本相同 | 保留原 Compose 项目、数据库、Redis、配置和挂载，只替换应用镜像 |
| 新版增表、改字段或改变余额、计费等数据含义 | 先用隔离副本验证增量迁移和必要的数据转换。即使自己只改前端，也要比较当前线上版本与 fork 基线的差异 |
| 更换服务器但保留原有外部数据库 | 核实网络、配置、应用数据目录及 Redis 的接入方式。数据库地址和数据集不变时无需重复搬库 |
| 新建独立数据库、改用不兼容的数据结构 | 需要保留旧数据时，安排备份恢复或转换、切换前停止旧写入、对账，再切换流量 |

### 切换前

1. 记录在线镜像版本及摘要、Compose 项目名、所用 `-f` 文件、`.env` 来源和实际挂载位置。核实 PostgreSQL 的主机、数据库名、PGDATA 及对应持久卷。换目录或项目名可能让 Compose 分配新卷。
2. 保持 `/app/data`、原配置、Redis 连接及数据库编号不变，沿用原有 `JWT_SECRET` 和 `TOTP_ENCRYPTION_KEY` 等有效密钥。不要重新运行安装脚本来生成配置。避免使用会删除卷的 `docker compose down -v`。
3. 备份数据库和应用数据，确认备份可还原。对比两版 `backend/migrations/`，也要看模型、计费与后台任务是否兼容。参考版本的 [InitEnt](https://github.com/Wei-Shaw/sub2api/blob/7c874acaf2f58dda0652ede6d23d3a707f2a5554/backend/internal/repository/ent.go#L139) 会在启动时应用待执行的 SQL，历史迁移有校验和。不要改写已经执行的 SQL。
4. 先把备份还原到隔离环境，使用独立 Redis 和应用数据副本，隔离真实支付、邮件和后台任务。核对迁移日志、用户数量、余额合计、原有 Key 调用、用量记录和扣费。不要让试跑容器连接生产库。

### 仅更新应用容器

以下示例假设沿用原项目、默认 Compose 文件且应用服务名为 `sub2api`，PostgreSQL 和 Redis 正常运行。先把原 Compose 文件中应用的 `image` 改成自己已验证的固定版本。在原部署目录执行，沿用原有的 `-p`、`-f`、`--env-file` 等参数。涉及不兼容迁移时先暂停写入，按实际迁移方案切换。

```bash
docker compose pull sub2api
docker compose up -d --no-deps sub2api
docker compose ps sub2api
docker compose logs --tail 100 sub2api
```

验证服务健康、登录、余额和一次受控调用后再恢复流量。若出现初始化界面或空数据，先停写并核对数据库与挂载，不要重新初始化。旧应用能兼容新库时可切回旧镜像。若数据库已发生不兼容变化，先处理切换后新增的订单和扣费，再执行演练过的回退或恢复方案，避免直接覆盖新数据。

## 下次接手要确认的三件事

1. 自有仓库的真实地址是什么，交接文件是否已随源码提交？
2. 目标提交的 CI、Security Scan 和 Release 试跑结果如何？
3. 计划采用哪种安装方式，第一版需要支持什么平台和具体业务场景？
