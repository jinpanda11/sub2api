# Sub2API 项目交接

项目目标是从 [Wei-Shaw/sub2api 原版](https://github.com/Wei-Shaw/sub2api) 建立独立维护的 API 网关，保留同步上游修复的能力。计划通过 PR、自动测试和版本发布支持商业运营。

最近更新：2026-12-25。以下状态以实际文件、Git 历史和 GitHub 运行记录为准。

## 当前状态

| 项目 | 已知状态 |
| --- | --- |
| 上游基线 | [上游提交 7c874acaf](https://github.com/Wei-Shaw/sub2api/tree/7c874acaf2f58dda0652ede6d23d3a707f2a5554)，当时 VERSION 为 `0.2.32`。当前 fork 在此基础上维护 |
| 自有 fork | https://github.com/jinpanda11/sub2api ，默认分支 `main`；`origin` 指向自有 fork，`upstream` 指向 Wei-Shaw/sub2api。交接文档已随 `main` 提交 |
| 本地工作区 | 交接文档原件目录保留；源码工作副本在同级 `sub2api-source`，当前位于 `main`。无限画布 fork 工作副本在同级 `infinite-canvas-source`，当前位于 `main` |
| 已合并改动 | PR #2 `0a2c2e722`：交接文档 + 自有安装/更新地址；PR #3 `25f17c74f`：智能路由；PR #4 `3c818610a`：无限画布集成；PR #5 `0c2144ab1`：交接更新；PR #6 `b8cb93704`：注册 Release 工作流；PR #7 `52518b5e3`：v1.0.0 发布；PR #8 `386e1a1c4`：发布记录；PR #9 `5be4e0c80`：CI shell 迁移 Ubuntu；PR #10 `bd375a4a0`：交接更新；PR #11 `06825c309`：无限画布同源内置 + 跨平台智能路由；PR #12 `af37631bd`：v1.0.1 发布；详见下文与发布记录 |
| 无限画布 fork | https://github.com/jinpanda11/infinite-canvas （fork 自 basketikun/infinite-canvas，MIT）。`main` 包含 `0b83eb3` Sub2API bridge，基于纯 Web 版 v1.1.0 附近提交；保留原作者信息和页面标识 |
| 发布进度 | 已发布 [v1.0.1](https://github.com/jinpanda11/sub2api/releases/tag/v1.0.1)（提交 `af37631bd`，`VERSION=1.0.1`）与 [v1.0.0](https://github.com/jinpanda11/sub2api/releases/tag/v1.0.0)。`AUTO_RELEASE` 未设置，仍为手动模式。GHCR `ghcr.io/jinpanda11/sub2api:1.0.1`（多架构 digest `sha256:2b7fd087003ce3c87800ef3186cc8b6aae9dafe0110e99334435edb071b7966c`）与 `:latest` 已发布。最新 main `af37631bd` 的 CI（run 51804577296）与 Security Scan（run 51804577395）均成功 |
| 部署进度 | 未记录生产部署。v1.0.1 起无限画布默认同源内置（静态构建随二进制/镜像打包，后端托管 `/canvas/`，SPA 页面 `/infinite-canvas`），不再依赖 `canvas.xiaoqie.xyz` 子域名；已合并到 `main`，尚未完成真实浏览器端到端联调 |

## 已合并改动

### PR #2 — 交接文档与自有安装/更新地址 `0a2c2e722`

- 新增 `AGENTS.md`、`PROJECT.md`、`CHANGELOG.md`、`发版指南.md`、`.github/workflows/start-release.yml`。
- 后台更新检查、二进制安装脚本、Docker 一键部署脚本、Docker Compose、Apple container 默认镜像及版本回退命令指向本 fork（`jinpanda11/sub2api` / `ghcr.io/jinpanda11/sub2api`）。
- 同步更新 `deploy/` 安装文档、systemd 文档链接和镜像源码仓库标签。
- Docker Compose 与 Apple container 默认镜像暂用 `ghcr.io/jinpanda11/sub2api:latest`；首次正式发布后应按发版指南固定到具体版本。

### PR #3 — 智能路由 `25f17c74f`

- `api_keys` 新增 `smart_routing_enabled`（默认 `false`），新增独立关联表 `api_key_route_groups(id, api_key_id, group_id, priority, created_at)`，迁移文件 `backend/migrations/254_add_api_key_smart_routing.sql`。
- 存量单分组密钥默认关闭智能路由并保持兼容；`api_keys.group_id` 保留为主分组/默认分组，开启时同步为首个路由分组。
- API Key Create / Update / Get / List、认证缓存、前端创建/编辑弹窗和列表支持 `smart_routing_enabled`、`route_group_ids`。
- 校验：开启时至少一个有效分组、不允许重复、分组存在且启用、用户有权限绑定；**禁止跨平台调度**，所有路由分组必须同平台。
- 网关调度：按模型目录和分组模型白名单过滤候选组，跳过没有启用账号支持当前模型的分组；当前组无可用调度账号或重试耗尽时自动 fallback 到下一组；空模型/探针请求不跨组。
- 调度成功后把生效分组回写到请求级 API Key 副本，扣费倍率、平台统计、usage log 的 `group_id`/`account_id`、粘性会话以实际承接请求的分组为准。
- 智能路由开启时阻止组级 `FallbackGroupID` 跳出配置列表。
- 新增单测覆盖同平台/模型目录过滤、主组无可用账号 fallback 到备组、全部失败标准错误、空模型不跨组。
- 已知边界：分组的批量替换（`UpdateGroupIDByUserAndGroup`）尚未同步迁移 `api_key_route_groups` 行；分组删除清理 route 行后，主分组/备用分组的联动提升和处理仍建议后续补充验证。

### PR #9 — CI shell 迁移 Ubuntu `5be4e0c80`

- `.github/workflows/backend-ci.yml` 的 `shell` job 从 `macos-15` 迁移到 `ubuntu-latest`。
- `deploy/apple-container.sh`、`deploy/tests/apple-container-test.sh` 的文件权限检查兼容 Darwin/Linux。
- 新增 `deploy/tests/fixtures/bin/plutil` 跨平台实现，Ubuntu CI 可运行 Apple container 生命周期测试。
- 合并后最新 main `5be4e0c80` 的 CI（run 51755698193）与 Security Scan（run 51755698184）均成功。

### PR #4 — 无限画布集成 `3c818610a`

- 新增 `server.canvas_url` / `SERVER_CANVAS_URL` 公共配置，默认 `https://canvas.xiaoqie.xyz`，设为 `off` 可关闭入口（设为 `off` 时前端隐藏侧栏入口）。
- `GET /api/v1/settings/public` 和 SSR 注入增加 `canvas_url`；CSP `frame-src` 自动放行 Canvas 子域名 origin。
- 新增 `frontend/src/views/CanvasView.vue` 和 `/canvas` 路由：
  - 独立子域名 iframe 加载 Infinite Canvas；
  - 选择已有 API Key，或在当前页面新建指定分组的 API Key（复用现有 Key/Groups 接口）；
  - 通过 `postMessage` 传递所选 API Key，严格校验 origin/source，不向画布暴露登录 JWT；
  - iframe 刷新后自动重新同步所选 Key，支持清除画布配置。
- 侧栏新增「无限画布」入口（未配置 `canvas_url` 时隐藏）。
- 新增 `deploy/nginx-canvas.example.conf`：Canvas 子域名静态站/容器反代，以及同源 `/v1/` 到 Sub2API 网关的反代示例。
- Infinite Canvas fork PR #1 / main commit `0b83eb3`：
  - `RuntimeConfig` 新增 `SUB2API_PARENT_ORIGIN`（默认 `https://xiaoqie.xyz`，容器启动时由环境变量注入）；
  - `apps/web/src/sub2api-bridge.ts` 接收 `sub2api:hello/configure/clear`，在现有渠道存储中更新 `Sub2API` 渠道和分组，拉取 `/v1/models` 并映射模型；
  - 纯 Web 的项目/素材仍保存在浏览器 IndexedDB/localforage，不做云同步；
  - 保留 MIT 协议、原作者信息和前端页面标识。

### PR #11 — 无限画布默认同源内置与 AI 工具开关 `06825c309`

- 新增后端 `backend/internal/web/infinite_canvas.go`：以 `//go:embed all:canvas_dist` 内嵌 Infinite Canvas 构建产物，默认在 `/canvas/` 同源提供；支持 SPA 路由回退 `index.html`，缺失资源返回 404。
- `/canvas` 307 跳转到 `/canvas/`；响应设置 `X-Frame-Options: SAMEORIGIN`，并把 CSP `frame-ancestors` 放开为 `'self'`。
- 保留 `INFINITE_CANVAS_STATIC_DIR`（静态目录覆盖）和 `INFINITE_CANVAS_UPSTREAM`（反代外部画布服务）作为可选覆盖；默认使用内嵌产物，开箱即用。
- `backend/internal/web/canvas_dist/` 提交 Infinite Canvas 生产构建产物（源仓库 `jinpanda11/infinite-canvas`，MIT，保留 LICENSE 与同步说明）。
- 前端页面路由从 `/canvas` 改为 `/infinite-canvas`（避免与后端 `/canvas/` 冲突），侧栏入口同步更新；`CanvasView.vue` 支持相对 `canvas_url` 解析，默认 `/canvas` 时 iframe 指向同源 `/canvas/`，并通过 postMessage 传递当前页面 origin 作为网关 `/v1` 基址。
- `server.canvas_url` / `SERVER_CANVAS_URL` 默认值从 `https://canvas.xiaoqie.xyz` 改为 `/canvas`；设为 `off` 时隐藏入口并让 `/canvas/` 返回未安装。外部 URL 配置仍兼容。
- Infinite Canvas fork：支持 `VITE_BASE=/canvas/` 子路径构建；React Router 使用 `import.meta.env.BASE_URL` 作为 basename；`SUB2API_PARENT_ORIGIN` 默认当前页面 origin；主题初始化内联脚本改为外部 `theme-init.js` 以兼容 CSP。
- `deploy/nginx-canvas.example.conf` 标记为可选的外部子域名部署示例；默认部署不再需要它。
- 同步 kiss-kedaya 的 AI 工具开关模块：新增 `SettingKeyAIToolsEnabled` / `ai_tools_enabled`（默认开启，opt-out），接入 `SystemSettings`、`PublicSettings`、SSR 注入、`/api/v1/settings/public`、管理员设置 GET/PUT 与审计 diff；后端 `InfiniteCanvasHandler` 通过 `WithAIToolsEnabledProvider(settingService)` 联动关闭 `/canvas/`。
- 前端 `FeatureFlags.aiTools` 接入侧栏「无限画布 / 批量生图」、仪表盘快捷操作、`useBatchImageAccess` 和路由守卫；`/infinite-canvas`、`/batch-image` 标记 `requiresAITools`。管理员后台「设置 → 功能开关 → AI 工具」新增开关（`SettingsView.vue`），关闭后隐藏入口并拦截直接访问。

### PR #11 — 跨平台智能路由同步 `06825c309`

- 以 kiss-kedaya 为蓝本重写/移植智能路由：跨平台候选分组、模型/协议过滤、倍率与渠道质量评分、健康冷却与半开探测、会话粘性绑定、请求级失败组兜底；新增 `api_key_routes.go`、`group_route_plan.go`、`group_route_quality.go`、`group_route_health.go`、`key_route_selection.go`，并在 `wire.go` / `channel_monitor_v2.go` 接入渠道质量缓存与 `RouteQualityRows`。
- 新增 `RouteGroupBindingCache`（`repository/gateway_cache.go`）持久化会话路由绑定；修复分组迁移/删除后的 `api_key_route_groups` 同步与主分组提升；API Key 更新/删除、分组迁移/删除及管理员改绑时主动清理 `route_group:*` 绑定。
- 请求上下文新增动态分组代理：智能路由切换后 `ctxkey.Group` 和计费分组跟随实际服务分组；切换分组时同步渠道映射、利润控制门、订阅绑定并复检分组计费资格，并按新分组释放/重新登记余额在途预留。覆盖 Messages（含 Gemini 分支）、Chat Completions、Responses、CountTokens、OpenAI 各文本/生图/搜索/计数入口、Gemini v1beta / Interactions / CachedContents、SystemOne、Web Search、Grok Media/Voice/Realtime、Live 与 Responses WebSocket。
- 智能路由选组跳过 composite 候选（入口分组为 composite 时也不切换离开），避免复用入口解析出的 composite 目标平台与请求体。
- 前后端支持跨平台候选分组选择、排序、移除与 `route_mode` / `route_group_count` / `is_smart_routing` 字段输出。
- 已补充 `smart_routing_test.go`、`key_route_billing_test.go`、`gateway_inflight_reservation_test.go`、`gateway_cache_route_group_test.go` 单测；仍需真实浏览器/生产环境端到端联调及数据库集成测试。

## 发布记录

### v1.0.1 — 2026-12-25

- 标签：`v1.0.1`
- 提交：`af37631bd`（`release: v1.0.1 (#12)`）；`backend/cmd/server/VERSION` = `1.0.1`
- GitHub Release：https://github.com/jinpanda11/sub2api/releases/tag/v1.0.1
- 附件：`checksums.txt`、`sub2api_1.0.1_linux_amd64.tar.gz`、`sub2api_1.0.1_linux_arm64.tar.gz`、`sub2api_1.0.1_darwin_amd64.tar.gz`、`sub2api_1.0.1_darwin_arm64.tar.gz`、`sub2api_1.0.1_windows_amd64.zip`
- GHCR 镜像：
  - `ghcr.io/jinpanda11/sub2api:1.0.1`（多架构 digest `sha256:2b7fd087003ce3c87800ef3186cc8b6aae9dafe0110e99334435edb071b7966c`）
  - `ghcr.io/jinpanda11/sub2api:latest` 指向同一 digest
  - `1.0.1-amd64` / `1.0.1-arm64` 已发布
- 发布方式：main `af37631bd` 的 CI（run 51804577296）与 Security Scan（run 51804577395）通过；`Start Release` 先以 `dry_run=true` 试跑（Start Release run 51806308945 -> Release run 51806331422 成功，不发布），再以 `dry_run=false` 正式发布（Start Release run 51807072480 -> 创建标签 `v1.0.1` -> Release run 51807096687 成功）。
- 迁移：无新增数据库迁移；升级自 v1.0.0 可直接使用（更早版本仍包含 `254_add_api_key_smart_routing.sql`）。
- 发布说明：`.github/release-notes/v1.0.1.md`

### v1.0.0 — 2026-12-25

- 标签：`v1.0.0`
- 提交：`52518b5e3`（`release: v1.0.0 (#7)`）；`backend/cmd/server/VERSION` = `1.0.0`
- GitHub Release：https://github.com/jinpanda11/sub2api/releases/tag/v1.0.0
- 附件：`checksums.txt`、`sub2api_1.0.0_linux_amd64.tar.gz`、`sub2api_1.0.0_linux_arm64.tar.gz`、`sub2api_1.0.0_darwin_amd64.tar.gz`、`sub2api_1.0.0_darwin_arm64.tar.gz`、`sub2api_1.0.0_windows_amd64.zip`
- GHCR 镜像：
  - `ghcr.io/jinpanda11/sub2api:1.0.0`（多架构 digest `sha256:9fc240a7d5fbb10b68e79ee67c1e892f1f7b16f6b98933b3351cc17c2d3cb140`）
  - `ghcr.io/jinpanda11/sub2api:latest` 指向同一 digest
  - `1.0.0-amd64` / `1.0.0-arm64` 已发布
- 发布方式：`Start Release` 的 `dry_run`（run 51751220318）成功；`v1.0.0` 标签触发正式 `Release`（run 51752174108）。首次正式发布因 macOS `shell` CI 队列阻塞无法满足 Start Release 的 CI 检查，按发版指南使用原版手工标签入口；首次推送 GHCR 因已有包未授权写入失败，授权包 Actions Write 后重跑成功。随后 PR #9 将 `shell` job 迁移到 Ubuntu 并补充跨平台测试夹具，最新 main CI 已全绿。
- 迁移：`254_add_api_key_smart_routing.sql`（`api_keys.smart_routing_enabled`、`api_key_route_groups`）
- 发布说明：`.github/release-notes/v1.0.0.md`

## 本地工作区与远程

- `sub2api-source/`：自有 fork 的源码工作副本；`origin` 为 `https://github.com/jinpanda11/sub2api.git`，`upstream` 为 `https://github.com/Wei-Shaw/sub2api.git`。
- `infinite-canvas-source/`：自有无限画布 fork 的源码工作副本；`origin` 为 `https://github.com/jinpanda11/infinite-canvas.git`，上游为 `https://github.com/basketikun/infinite-canvas.git`。
- 交接文档已随自有 `main` 提交；`AGENTS.md` 使用 `git add -f` 纳入版本控制。
- 此前合并的 PR 分支可以删除；新开发仍从最新 `main` 建独立分支。所有开发分支统一在 `sub2api-source` 中创建和切换，不使用 `git worktree add` 创建额外的 `sub2api-wt-*` 目录。

## 源码导览

| 要找的内容 | 从这里开始 |
| --- | --- |
| 入口与版本 | `backend/cmd/server/`，`VERSION` 存放不带 v 的版本号 |
| API 路由与业务 | Go、Gin。先看 `backend/internal/server/` 和 `handler/`，再沿调用进入 `service/`、`repository/` |
| 数据与缓存 | PostgreSQL、Redis。Ent 模型在 `backend/ent/`，SQL 迁移在 `backend/migrations/` |
| 智能路由 | `backend/internal/service/{smart_routing.go,api_key_routes.go,key_route_selection.go,group_route_plan.go,group_route_quality.go,group_route_health.go,api_key_route_billing.go}`、`gateway_scheduling.go`、`api_key_service.go`、`repository/gateway_cache.go`、`backend/migrations/254_add_api_key_smart_routing.sql`；前端在 `frontend/src/views/user/KeysView.vue` |
| 无限画布宿主 | `frontend/src/views/CanvasView.vue`、`backend/internal/web/infinite_canvas.go`、`backend/internal/web/canvas_dist/`、`backend/internal/config/config.go` 的 `ServerConfig.CanvasURL`、`backend/internal/service/setting_public.go` |
| AI 工具开关 | `backend/internal/service/domain_constants.go` 的 `SettingKeyAIToolsEnabled`、`setting_parse.go`、`setting_public.go`、`setting_update.go`、`handler/admin/setting_handler*.go`、`frontend/src/views/admin/SettingsView.vue`、`frontend/src/utils/featureFlags.ts`、`frontend/src/router/index.ts` |
| 无限画布 fork | `apps/web/src/sub2api-bridge.ts`、`apps/web/src/router.tsx`、`apps/web/src/constant/runtime-config.ts`、`packages/shared/src/runtime.ts`、`apps/web/index.html`、`packages/workbench/public/theme-init.js`、`apps/web/docker-entrypoint.sh` |
| 前端 | Vue 3、TypeScript、pnpm。页面在 `frontend/src/views/`，请求在 `frontend/src/api/`，另有 `components/`、`stores/` 和 `i18n/` |
| 构建与发布 | `.github/workflows/`、`.github/release-tools/`、`.goreleaser.yaml`。原版负责构建制品，新增入口负责检查提交、创建标签和调用发布 |
| 安装和升级 | `backend/internal/service/update_service.go`、`deploy/install.sh`、`deploy/docker-deploy.sh` 和实际使用的 Compose 文件 |

## 开发和发布的分工

日常功能通过独立分支和 PR 合入自己的 `main`。同步上游时用 `git fetch --no-tags upstream` 获取历史，在独立分支比较并合并所需改动，保留自己的版本和更新来源。不要把上游标签批量推送到自己的仓库。

| 文件 | 用途 |
| --- | --- |
| `CHANGELOG.md` | 记录本 fork 的未发布改动和已发布历史，供维护者查阅 |
| `backend/cmd/server/VERSION` | 记录当前源码的版本，原版发布工具会校验它和标签是否一致 |
| `.github/release-notes/vX.Y.Z.md` | 单个版本的公开说明。自动发版要求在同一次 main 提交中新增它并提高 VERSION |

若 `AUTO_RELEASE=true`，符合条件的发版 PR 合并后可能直接发布。首次验证建议保留手动模式。发布成功后记录标签、制品、镜像和迁移要求。上线另行根据部署环境安排。

## 无限画布部署与验证

默认已同源内置，不需要独立子域名、额外容器或 Nginx 反代，也不做项目/素材云端保存。

1. **默认部署**：Sub2API 二进制/镜像已内嵌 Infinite Canvas 静态产物，后端在 `/canvas/` 同源托管；默认 `server.canvas_url=/canvas`，重启后侧栏出现「无限画布」入口（前端页面路径 `/infinite-canvas`）。
2. **关闭入口**：管理员后台「设置 → 功能开关 → AI 工具」关闭 `ai_tools_enabled` 后，隐藏侧栏与仪表盘入口，拦截 `/infinite-canvas`、`/batch-image`，并让 `/canvas/` 返回未安装（无需重启）；也可用 `SERVER_CANVAS_URL=off` 强制关闭入口。
3. **可选覆盖**：
   - `INFINITE_CANVAS_STATIC_DIR=/path/to/canvas-build`：挂载外部 Infinite Canvas 静态构建目录覆盖内嵌产物（目录需含 `index.html`）；
   - `INFINITE_CANVAS_UPSTREAM=http://127.0.0.1:3000`：反代外部画布服务（优先级最高）；
   - `SERVER_CANVAS_URL=https://canvas.example.com`：使用外部子域名画布，此时参考 `deploy/nginx-canvas.example.conf` 配置 Nginx/TLS，并设置 Canvas 的 `SUB2API_PARENT_ORIGIN` 为主站 origin。
4. **重新生成内嵌产物**：在 `infinite-canvas-source` 以 `VITE_BASE=/canvas/ pnpm --filter @infinite-canvas/web build` 构建，将 `apps/web/dist/.` 同步到 `backend/internal/web/canvas_dist/`（保留 `LICENSE` 和 `README.md`）。
5. **联调检查**：侧栏进入 `/infinite-canvas`、iframe 加载 `/canvas/`、选择已有 Key、新建指定分组 Key、画布拉取模型列表、文本/图片/视频请求正常并进入 Sub2API 用量日志、智能路由 Key 的主备分组切换正常、iframe 刷新恢复配置、浏览器控制台无 CSP/资源路径错误。

## 后续发布与待处理

1. CI 的 `shell` job 已在 PR #9 迁移到 Ubuntu（跨平台 `stat` + `plutil` 测试夹具），最新 main CI 全绿；后续无需 macOS runner 即可使用 Start Release。
2. 确认 `AUTO_RELEASE` 保持未启用；下一次发布前更新 `VERSION` 和 `.github/release-notes/vX.Y.Z.md`，可按 `Start Release` 试跑后正式发布。
3. 生产部署前按 `1.0.0` 固定 Compose / Apple container 镜像标签；核对 GHCR 包 `ghcr.io/jinpanda11/sub2api` 的 Actions 写入权限和可见性。
4. 无限画布部署到 `canvas.xiaoqie.xyz` 并完成 DNS/TLS/Nginx 和真实浏览器端到端联调。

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

## 下次接手要确认

1. v1.0.1 已发布，但无限画布同源内置仍未完成真实浏览器端到端联调；确认 `/infinite-canvas`、`/canvas/`、CSP 与静态资源加载正常。
2. 下一次发布前检查 `AUTO_RELEASE`、GHCR 包权限、`VERSION` / release notes 及最新 main CI/Security Scan 状态。
3. 智能路由核心、剩余 Handler 入口、跨组在途预留与路由绑定清理已完成并过单测；仍需真实浏览器/生产环境端到端联调、数据库集成测试，并确认特殊入口（WebSearch/Grok 媒体/音频/Live）的平台准入仍按入口分组校验是否符合跨平台预期。
4. 同步上游前检查 `infinite-canvas` 上游存储格式和版本变化；画布 fork 只保留最小 bridge 补丁并保留原作者信息。
