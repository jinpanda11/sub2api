# 变更记录

这里记录本 fork 相对 [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) 的改动。上游版本见[原版发布记录](https://github.com/Wei-Shaw/sub2api/releases)。当前已发布版本见下文。

## 未发布

### 开发与发布

- CI 的 `shell` 检查迁移到 Ubuntu，`apple-container` 权限校验和 `plutil` 测试夹具兼容 Linux，不再依赖 macOS runner；合并后 main 的 CI 与 Security Scan 全部通过。

## [v1.0.0](https://github.com/jinpanda11/sub2api/releases/tag/v1.0.0) — 2026-12-25

### 开发与发布

- 新增 [Start Release](.github/workflows/start-release.yml) 入口，默认试跑。正式发布前核对主分支提交、版本号、已有标签和两项 GitHub 检查，再调用原版 Release。
- 增加可选的自动发版模式。启用后，合并版本升级和对应说明可触发发布。接入自有仓库后已用于 v1.0.0 的试跑和正式发布；AUTO_RELEASE 仍保持未启用。
- 补充 [发版指南](发版指南.md)、[协作约定](AGENTS.md) 和 [项目交接](PROJECT.md)，记录首次接入、验证及后续维护流程。

### 安装与更新

- 后台更新检查、二进制安装脚本、Docker 一键部署脚本、Docker Compose、Apple container 默认镜像及版本回退命令改为指向本 fork（`jinpanda11/sub2api` 与 `ghcr.io/jinpanda11/sub2api`）。
- 同步更新 `deploy/` 安装文档、systemd 文档链接和镜像源码仓库标签。

### 智能路由

- API 密钥支持开启智能路由并绑定多个同平台分组，按列表顺序调度；跳过账号模型目录不支持当前模型的分组，当前组无可用调度账号时自动 fallback，扣费倍率、平台统计和请求日志按实际承接请求的分组记录。
- `api_keys` 新增 `smart_routing_enabled`，新增独立关联表 `api_key_route_groups`（迁移 `254_add_api_key_smart_routing.sql`）；存量单分组密钥默认关闭智能路由并保持兼容。
- 密钥创建/编辑弹窗新增智能路由开关、路由分组排序和同平台分组添加；密钥列表展示备用分组标记。

### 无限画布

- 新增 `/canvas` 页面：通过独立子域名 iframe 加载 Infinite Canvas，支持选择已有 API Key 或在当前页面新建指定分组的 Key，并通过 postMessage 同步配置。
- 新增 `server.canvas_url` / `SERVER_CANVAS_URL` 公共配置、CSP `frame-src` 放行和 Nginx 示例 `deploy/nginx-canvas.example.conf`。
- Infinite Canvas fork 增加 Sub2API bridge：自动创建/更新 Sub2API 渠道、拉取模型列表并保存 Key 到画布浏览器存储；画布项目/素材仍仅保存在浏览器，不做云同步。

### 升级影响

- 更新检查仓库、安装脚本默认地址和默认镜像地址已指向本 fork；Docker Compose 与 Apple container 默认暂用 `ghcr.io/jinpanda11/sub2api:latest`；本次发布镜像为 `1.0.0`，生产部署前请按实际版本固定镜像标签，并核对实际使用的 Compose 文件、环境变量和镜像配置。
- 智能路由新增迁移 `254_add_api_key_smart_routing.sql`（新增列与表）。存量密钥默认关闭智能路由，原单分组行为不变；回退到旧版本前需评估新增列/表的兼容性。
- 无限画布为独立子域名部署：需配置 `SERVER_CANVAS_URL`（默认 `https://canvas.xiaoqie.xyz`，设为 `off` 隐藏入口）、Canvas 的 `SUB2API_PARENT_ORIGIN`、Nginx `/v1/` 反代和覆盖子域的 TLS 证书；未配置时不影响现有 Sub2API 功能。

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
