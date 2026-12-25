# 变更记录

这里记录本 fork 相对 [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) 的改动。上游版本见[原版发布记录](https://github.com/Wei-Shaw/sub2api/releases)。当前尚无本 fork 已发布的版本。

## 未发布

### 开发与发布

- 新增 [Start Release](.github/workflows/start-release.yml) 入口，默认试跑。正式发布前核对主分支提交、版本号、已有标签和两项 GitHub 检查，再调用原版 Release。
- 增加可选的自动发版模式。启用后，合并版本升级和对应说明可触发发布。接入自有仓库后的实际运行结果待确认。
- 补充 [发版指南](发版指南.md)、[协作约定](AGENTS.md) 和 [项目交接](PROJECT.md)，记录首次接入、验证及后续维护流程。

### 安装与更新

- 后台更新检查、二进制安装脚本、Docker 一键部署脚本、Docker Compose、Apple container 默认镜像及版本回退命令改为指向本 fork（`jinpanda11/sub2api` 与 `ghcr.io/jinpanda11/sub2api`）。
- 同步更新 `deploy/` 安装文档、systemd 文档链接和镜像源码仓库标签。

### 升级影响

除工作流与文档外，本次也修改了更新检查仓库、安装脚本默认地址和默认镜像地址。Docker Compose 与 Apple container 默认暂用 `ghcr.io/jinpanda11/sub2api:latest`，首次发布后应按发版指南固定到具体版本；已有部署请核对实际使用的 Compose 文件、环境变量和镜像配置。未修改数据库结构、计费逻辑或 API 行为。

<!--
维护说明
1. 普通 PR 将用户可见变化归入「未发布」，按需分为新增、改进、修复、升级影响。
2. 准备发版时，从这里提取公开说明到 .github/release-notes/vX.Y.Z.md。
   Start Release 不会自动读取 CHANGELOG.md。
3. 确认正式发布成功后，将本批记录移至新的版本小节，保留「未发布」用于下一轮。
   首次发布时同步删除开头的「尚无」说明。以下格式仅作模板，不代表已经发布。

## [vX.Y.Z](https://github.com/OWNER/REPO/releases/tag/vX.Y.Z) — YYYY-MM-DD

### 新增

- 用户现在可以完成的具体操作及对应 PR。

### 修复

- 触发条件、原有问题和修复后的行为。

### 升级影响

- 配置变化、数据迁移顺序、兼容性和回滚条件。没有影响时可省略。
-->
