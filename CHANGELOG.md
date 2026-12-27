# 变更记录

这里记录本 fork 相对 [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) 的改动。上游版本见[原版发布记录](https://github.com/Wei-Shaw/sub2api/releases)。当前已发布版本见下文。

## 未发布

### 新增

- 邀请返利支持二级返利：A 邀请 B、B 邀请 C 时，C 充值/兑换/管理员加余额后 B 得一级返利、A 得二级返利（只到两跳，不产生三级）；历史已有邀请关系自动兼容。新增全局设置「二级返利比例」（`affiliate_rebate_rate_level2`，默认 0 关闭，一级+二级合计不超过 100）。
- 新增返利追回（clawback）：被邀请人支付订单退款成功时，按该订单实际入账的一级/二级返利及退款比例追回（支持部分退款累计、幂等、冻结期净额扣回）；管理员扣减用户余额时，按 FIFO 追回升级后管理员充值产生的剩余返利（`set` 降低余额触发、`set` 提高余额不产生返利）。追回只扣返利额度（冻结 → 可用 → 负额度欠款），不修改主余额；欠款期间禁止转余额/提现，后续返利自动抵扣。
- 新增迁移 `260_two_level_affiliate_rebate.sql`：`user_affiliate_ledger` 增加 `rebate_level`、`via_user_id`、`source_type`、`source_ref_id`、`event_key`；`user_affiliates` 增加 `aff_clawed_back_quota`；新增管理员充值返利批次表 `user_affiliate_admin_recharge_lots`。升级前历史流水保持 legacy，不参与追回。
- 用户端邀请返利页展示一级/二级比例与邀请名单、累计返利、已扣回、净返利、待抵扣欠款；管理端设置页新增二级返利比例，返利记录新增流水类型（入账/扣回）、层级、中间邀请人，邀请记录与用户概览展示累计/已扣回/净额/二级人数。
- 绑定邀请人新增防环校验，拒绝循环邀请（含历史链路上的多跳成环）；返利入账侧对自返/重复受益人做兜底跳过。

### 升级影响

- 需应用迁移 `260_two_level_affiliate_rebate.sql`；新列均有默认值，旧版本二进制可兼容读取。二级返利默认关闭，需在后台设置二级比例后启用。
- 历史已结算返利不重算、不追溯扣回；仅升级后新产生的返利流水（`source_type` 非 legacy）参与退款/管理员扣减追回。
- 返利欠款保存在 `user_affiliates.aff_quota` 的负值中，用户端以「待抵扣」展示；如需防刷建议运营把返利冻结期配置到覆盖退款窗口。

### 修复

- 修复无限画布生成图片后已扣费却提示「图片生成未完成」的问题：内嵌画布重新构建并包含 `data:` URL 直接解码为 Blob 的修复，生图结果不再经过被 CSP `connect-src` 拦截的 `fetch(data:...)`；同时为 `/canvas` 的 CSP 放行 `connect-src`/`img-src` 的 `data:` 与 `blob:`，并覆盖参考图读取、媒体读取与对象存储上传等路径。
- 修复智能路由 API Key 调用生图接口时被入口主分组拦截的问题：`/v1/images/generations`、`/v1/images/edits`、异步图片任务、Grok 媒体与 `/v1/responses`（HTTP/WebSocket）不再用主分组（例如 Anthropic 分组）的 `allow_image_generation` 提前返回 403，而是交由智能路由候选分组按目标平台和生图开关筛选，正确选择 OpenAI/Grok 等支持生图的分组。
- 智力状态代码审查问题集中修复：动画产物改为短时签名令牌保护的同源渲染端点（独立严格 CSP + `sandbox allow-scripts`），避免 `srcdoc` 继承后台 CSP 导致动画脚本无法执行；重写动画包装文档，修复模型内容中的 `<head>` 字符串可干扰 CSP 注入的问题。
- 标准审计调度可靠性：提交返回 `done`/`partial` 时先落库为可轮询状态并立即拉取结果；429/503 按 `Retry-After` 设置冷却并写入下次审计时间，5xx/网络等瞬态错误按最近失败次数指数退避（1/5/15 分钟），达到阈值才记录错误结果；`submitting` 状态恢复轮询；超过 24 小时未收敛的活跃审计任务在清理时标记为 `unknown`。
- 检测目标与历史数据一致性：配置更新不再覆盖调度时间戳，改为独立调度更新；修改模型时自动清空旧基线、重置调度并按模型隔离历史探针/动画/审计记录，旧模型审计任务完成时直接忽略；手动触发校验目标及对应检测开关；删除分组最后一个目标时禁用该分组的内部探测 Key，探测 Key 有效期改为 24 小时并过滤已过期 Key。
- 普通用户只读隔离：`GET /api/v1/intelligence/status`、`/runs`、`/artifacts/:id` 按用户可访问的启用分组与有效订阅过滤，并剥离 chanshui/网关内部地址、审计协议/板块/超时、调度时间、基线、审计任务内部 URL 与编号等元数据；用户只读路由增加重查询限流。
- 保留身份保护：禁止通过注册、OAuth、邮箱绑定、个人资料或管理员接口使用内部探测邮箱与用户名；修复状态聚合 N+1 查询并改为批量读取，数据库错误不再被吞掉；综合服务分改用与状态一致的 `EffectiveRate`，修复答案后附带算式时的数字解析、模型日期版本后缀归一化、SSE 单行超长归类为响应过大、聊天接口补传 `max_tokens` 等。
- 管理端受限密钥权限目录新增 `intelligence.read`、`intelligence.targets.write`、`intelligence.run`；调度器延长 leader lock TTL、支持停止时取消在途周期，所有脱离请求的写库操作统一增加超时与错误日志。
- 智力状态前端：修复百分比双 `%`；动画加载失败提供重试并在旧动画存在时同时展示最新失败信息；配置弹窗过滤停用分组、补齐 15 个审计板块、按目标/动画/审计开关禁用触发按钮、基线 IQ 校验大于 0 且不超过 100；时间按当前界面语言与浏览器本地时区显示；趋势条补充逐条可访问文本；普通用户隐藏内部服务信息；状态轮询刷新不再丢请求。
- 二次复审修复：过期或状态异常的探针 Key 在网关鉴权早期直接拦截；探针 Key 禁用改为事务化（锁分组目标行）并失效认证缓存；瞬态审计失败改为按近期失败任务计数执行 1/5/15 分钟退避并在阈值记录错误，避免纯瞬态失败永久停留 1 分钟；旧模型审计任务在轮询失败/超时/提交中断路径也不再写入新模型错误结果，且不再阻塞新模型审计提交。
- 普通用户状态脱敏进一步清理 `decision_reason` 中的基线数值、探针列表与审计任务内部字段，并省略清零后的 `next_*` 时间；模型变更时后端以单条 SQL 原子更新配置与调度并清空 `last_*`，前端编辑模型保存时自动清空旧基线；旧 OAuth 路径显式拒绝内部探针邮箱；渲染 iframe 使用 API 基地址并允许配置的前端/CORS 来源嵌入，打开弹窗或加载失败时刷新渲染令牌；审计结果与基线改为事务保存、旧模型动画产物不再对普通用户可读、速度趋势图补充逐条无障碍文本。
- 标准审计回调地址与站点地址拆分：系统设置中的「站点地址」恢复为仅用于邮件密码重置等站内链接，智力状态的标准审计回调地址改为在「智力状态 → 检测配置 → 标准审计设置」中单独配置（留空回退站点地址），不影响密码重置链接；同时显示当前 chanshui 审计服务地址。存量 `expires_at IS NULL` 的旧探针 Key 会被网关拒绝并在下次探测时轮换；渲染 iframe 在令牌临近过期/页面恢复可见时自动刷新，刷新失败回退内联产物；跨源嵌入允许的来源补充运行时站点地址并校验 http(s)；模型变更时清空旧基线输入且允许显式填写新基线。
- 审计回调设置安全加固：修改审计回调地址仅限全权管理员（不再授予受限密钥 `intelligence.settings.write`），地址必须为 HTTPS（本地调试允许 `http://localhost`）、禁止 userinfo/查询参数/私网地址，且必须与站点地址同源或属于部署配置允许的站点来源；前端设置加载不再覆盖用户输入，关闭弹窗时清理旧值；渲染令牌刷新增加 5 分钟提前量与 15 分钟刷新上限，并在组件卸载/回退时清理定时器。
- 复审 P3 清理：审计回调地址校验补充默认端口/尾点归一化、CGNAT/文档/基准/保留地址段校验，保存与读取均校验；修改设置接口要求 step-up 2FA 并纳入管理员审计动作；动画令牌刷新增加 30 秒最小间隔防止客户端时钟超前循环，静态动画判定排除注释、`animation: none`/未使用 `@keyframes`、`<header>` 误匹配并支持 Web Animations API；前端审计设置保存递增加载序号避免旧请求覆盖；chanshui 移植代码移除糖果题 panic、限制重试次数、预编译正则并按 10 分钟轮次缓存题库；补充对应边界与端到端测试。
- 动画题要求真实播放动画：提示词明确要求鹈鹕踩踏、车轮旋转等持续循环运动，优先使用 SMIL/CSS `@keyframes`，禁止输出静态 SVG；后端拒绝 `hasAnimation=false` 的静态产物并记录失败原因；修复提取模型 HTML 时丢弃 `<svg>` 前 `<style>`/`<script>` 导致 CSS 动画不生效的问题；页面 iframe 不再懒加载，生成后立即播放动画。
- 推理探针题库改为来自 chanshui 仓库（MIT License，上游 commit `32dd365fb1ba89cbf9cbd53c3cbd775f8b99f0cd`）：移植其 `internal/iq` 的 9 题参数化生成器、URL/Hex/Base64 编码器与判分器到 `backend/internal/intelligenceiq/`（保留 LICENSE 与来源声明）；每 10 分钟轮次按轮次种子确定性生成同一套 9 题并轮换 Q1-Q9，同一轮所有目标做同一题，使用 chanshui 判分规则（满分才计通过）；推理探针超时/输出预算调整为 120 秒/8192 tokens；旧本地 12 题仅保留用于迁移前历史记录的回退展示，不再用于新探测。


## [v1.1.2](https://github.com/jinpanda11/sub2api/releases/tag/v1.1.2) — 2026-12-26

### 改进

- 智力状态页面开放给所有登录用户只读访问：路由调整为 `/intelligence`（旧 `/admin/intelligence` 自动重定向），侧栏对所有用户显示；普通用户可查看状态、标准审计、动画和题目答案，不能修改检测配置或触发检测，仅管理员保留「检测配置」、编辑与立即审计入口。新增只读接口 `GET /api/v1/intelligence/status`、`/runs`、`/artifacts/:id`。
- 检测记录支持核对题目与答案：卡片新增「查看题目与答案」入口并展示最近题目摘要，弹窗列出最近 50 次检测的题干、标准答案、模型最终答案、耗时/错误及可展开的原始响应；新增迁移 `259_intelligence_probe_prompt.sql` 保存实际发送的题面（历史记录自动按题库回退）。
- 动画题可靠性与诊断：生成超时提高到 240 秒、HTML 上限提高到 512KB、流式响应上限提高到 2MB；卡片在无产物时显示最近一次动画题失败原因与时间；页面每 15 秒自动刷新并在触发后自动刷新；调度器缩短 leader lock TTL，并并发执行轻量探针与动画任务，缩短手动触发等待时间。

### 修复

- 管理后台「安全与认证 → 注册设置」中的站点地址（原「前端地址」）不再依赖“邮箱验证/忘记密码”开关隐藏，始终可配置；文案明确说明用于邮件重置链接与智力状态标准审计等后台回调，并修正智力状态页面的配置路径提示。
- 修复动画题生成失败或完成后页面不自动刷新、用户长时间看不到结果且无法得知失败原因的问题；提示关闭动画题的检测目标无法手动生成动画。

## [v1.1.1](https://github.com/jinpanda11/sub2api/releases/tag/v1.1.1) — 2026-12-26

### 新增

- 新增管理后台「智力状态」页面（`/admin/intelligence`）与侧栏入口：按“分组 + 模型”配置检测目标，默认每 10 分钟通过真实网关请求解一道推理题，展示最近 50 次/近 24 小时通过率、50 点探针趋势、首字平均/完成 P95 速度趋势、综合服务分、24 小时真实请求缓存率及状态（近期稳定/近期波动/近期高风险/请求异常/观察中）。
- 新增动画题：默认每小时让模型生成鹈鹕骑自行车 SVG/HTML 动画，产物经结构校验并在无同源权限的 `sandbox="allow-scripts"` iframe 中渲染，不计入通过率和服务分。
- 接入 chanshui 标准审计（默认 `https://chanshui.cc`，可用 `INTELLIGENCE_CHANSHUI_URL` 覆盖）：按目标低频排队提交（全局 1 次/分钟，遵守 `Retry-After`），持久化轮询状态与结果快照，展示 IQ 分数/基线、模型指纹匹配/疑似掺水、接口完整性分数与覆盖率、评分版本与结论；指纹不一致直接判疑似掺水，IQ 低于基线 10 分或 85% 判降智，前 3 次完整审计最高分自动作为基线（可手动设置/清除）。
- 检测目标配置弹窗支持增删改、启停、探测/动画/审计间隔、审计板块与协议、超时与 IQ 基线，以及立即探测、立即生成动画、立即审计排队。
- 新增迁移 `258_intelligence_probes.sql`，创建 `intelligence_probe_targets`、`intelligence_probe_runs`、`intelligence_probe_artifacts`、`intelligence_audit_jobs`、`intelligence_audit_results` 五张独立表。
- 新增内部探测身份：隐藏系统用户持有每分组探测 Key（`sk-intel-` 保留前缀），认证中间件对探测凭证跳过余额/订阅/扣费门槛并保留分组可用性校验；探测流量从真实请求缓存率统计中排除。

### 改进

- GitHub Actions 工作流收敛：CI 收敛为 `main` push、目标 `main` 的 PR 和手动触发，按改动路径过滤后端/前端/shell/release helpers；PR 自动取消旧运行并跳过集成测试与 lint，`main` 保留完整门禁。Security Scan 仅在 `main` push、每周定时与手动触发；移除在 fork 永不执行的 CLA 工作流。

### 修复

- 修复无限画布打开/同步配置时拉取 `/v1/models` 失败：模型发现请求改为仅鉴权、跳过余额/订阅/配额计费门槛（对齐 kiss-kedaya）；画布自动创建的 `Infinite Canvas` Key 优先把有效订阅分组排在主路由，并在复用旧 Key 时自动修复路由分组顺序与智能路由状态。
- 修复同源内置无限画布调用模型时报 `EvalError`：`/canvas/` 响应的 CSP 在原有 `frame-ancestors 'self'` 放宽基础上增加 `script-src 'unsafe-eval'`，允许画布用 `new Function()` 执行 provider 协议脚本；该放宽仅作用于 `/canvas` 路由，主站其余页面 CSP 不变。
- 工单详情将不显眼的纯图标关闭按钮改为回复发送栏旁带文字的「关闭工单」按钮（用户端与管理端 `/admin/tickets` 共用），避免管理员找不到关闭工单入口；已关闭工单仍通过底部栏的「重新打开」恢复。
- 无限画布同源内置产物更新：移除空白的「默认渠道」占位，Sub2API 配置成功时只保留自动创建的 `Sub2API` 渠道并清除旧的 `default` 占位渠道，避免误导用户去配置无效渠道。

### 升级影响

- 需要在后台「系统设置 → 前台地址」配置公网 HTTPS 地址，chanshui 标准审计才能通过 Sub2API 网关入口审计目标分组；未配置时页面提示且审计记录失败。
- 使用自建 chanshui 服务时可通过 `INTELLIGENCE_CHANSHUI_URL` 指向实例地址；标准审计仍受 chanshui 的提交限频约束，多目标按全局每 60 秒一次排队。
- 新接口未加入受限管理密钥权限目录，默认仅全权管理员/全权管理密钥可用。
- 新增探测/审计会以隐藏内部用户产生正常网关用量日志（不计入真实缓存率），但不影响普通用户余额、订阅与配额；未启用任何检测目标时不会发起探测。

## [v1.1.0](https://github.com/jinpanda11/sub2api/releases/tag/v1.1.0) — 2026-12-26

### 智能路由（持久化、选组与健康语义对齐 kiss-kedaya）

- 统一智能路由谓词：`CandidateGroupIDs()`、`RouteMode()`、`RouteGroupCount()`、`IsSmartRouting()` 与各选组入口都以 `SmartRoutingEnabled` 为同一口径；开关关闭时即使残留多条路由列表也只按主分组调度，避免“多组选号、单组计费”的分叉。
- 候选组迭代器：候选分组优先从 scheduler snapshot 解析，减少每候选 DB 查询；逐候选校验模型白名单、生图意图权限、`/v1/messages` dispatch 权限、可调度平台，按候选渠道映射后的模型选号，并缓存候选订阅预检结果。
- 健康结算语义：本地选组失败只释放半开探针、不再冷却健康分组；请求取消自动释放探针且不记失败；新增 `ReleaseActiveRouteProbe` / `ResetActiveRouteAttemptOutcome`；按客户端断开、零输出/不完整流、WS 终态、上游写出状态、cyber/请求级错误细分成功/失败/中性；上游失败立即按 CAS 删除会话路由绑定；`WithRouteHealthOutcomeContext` 支持脱离请求的异步健康结算且并发只结算一次。
- 持久化与 API：Create/Update 与路由表替换放入同一事务（含有限重试与分组外键映射）；智能路由去重后不足两个分组时关闭开关且不写路由行；主分组与路由首项不一致直接拒绝；响应回填 primary group；请求/响应兼容 `group_ids` 别名（与 `route_group_ids` 冲突时返回 400）；智能路由 Key 仅传 `group_id` 的快捷更新返回 `API_KEY_SMART_ROUTES_REQUIRE_GROUP_IDS`。
- 补充 core selection/iterator、健康生命周期、原子持久化、资格复检/在途预留增量、`/v1/models` 并集与前端交互测试。

### 改进

- 智能路由前端对齐 kiss-kedaya 交互：API 密钥编辑弹窗中主路由始终直接展示，备用路由默认折叠（可展开查看数量、顺序，上移/下移/移除），新增候选分组后自动展开一次便于确认顺序。
- 智能路由添加分组下拉改用与单分组一致的分组选择组件，展示平台、名称、倍率、订阅类型和描述；分组存在渠道监控数据时展示健康点（复用 `/channel-monitors` 的 `group_name` + `primary_status`，监控关闭或无数据时不渲染）。
- 密钥名称为空或智能路由列表为空时标红对应字段并阻止提交，不再只弹全局错误提示。
- 密钥列表与管理员用户密钥弹窗中，智能路由 Key 的快捷改组被禁用并提示到编辑弹窗调整路由顺序，避免后端拒绝请求或清空备用路由；管理员弹窗新增「智能路由 +N」/「单分组」标识。
- 前端兼容后端 `group_ids` 字段：`ApiKey` 的 `route_group_ids` 缺失时回退读取 `group_ids`，`CreateApiKeyRequest` / `UpdateApiKeyRequest` 增加可选 `group_ids`；`keysAPI.create`/`update` 仍发送 `route_group_ids`（后端继续接受该字段）。

### 智能路由（运行期绑定与在途预留补齐）

- 切组复检补齐：目标分组上重新校验 API Key 状态/过期/额度、用户状态、Key 身份一致性（`UserID` 与 `User.ID`、`GroupID` 与 `Group.ID`）、余额或订阅限额与 user×platform 配额；Key 限速窗口只读复核，RPM 改用只读 `CheckAPIKeyRouteRPM`，不再重复递增准入时已计过的计数。简易模式沿用准入语义（默认跳过；开启 Key 窗口限额时执行数据库权威检查）。
- 订阅绑定身份守卫：`resolveAPIKeyRouteSubscription` / `validAPIKeyRouteSubscription` 要求订阅 `UserID`/`GroupID` 与 Key 选中分组一致（含预加载 `User`/`Group` 关联），停用的目标分组与不一致的 Key 快照直接拒绝。
- 切组绑定集中化：新增 `bindSelectedKeyRoute`，统一完成利润门重绑、订阅解析、资格复检、在途预留重算和渠道映射刷新；已接入 Gateway Messages（含 Gemini 分支）/Chat/Responses/CountTokens、OpenAI Responses/Messages/Chat/Embeddings/Images/AlphaSearch/CountTokens/WebSocket、Gemini v1beta/Interactions/CachedContents、SystemOne、Web Search、Grok Media/Voice。
- 在途预留增量重算：新增可选缓存能力 `AdjustInflightBalance`（余额维度原地调整）与 `SetInflightScope`（订阅/API Key scope 原地设置），Lua 内完成「其他在途 + 新估算 ≤ 缓存余额」判定与金额更新，切组不再先释放再全额重预留；余额调整被拒时回滚 scope 并保留旧预留。缓存未实现可选能力时回退「先新增、后释放旧预留」，对外语义不变。
- `/v1/models` 多候选并集：智能路由 Key 按 `CandidateGroupIDs()` 逐候选解析并校验授权（启用、绑定资格或有效订阅；强制平台路由还要求平台可承接），按各分组自身模型白名单与渠道目录过滤后合并去重（主分组优先、顺序稳定）。非智能路由 Key 输出不变。

### 已知未完成

- 未做真实浏览器/生产端到端联调与数据库集成测试；在途预留增量与 Lua 脚本仅由进程内与 `miniredis` 单测覆盖。

### 工单系统（后端）

- 移植 kiss-kedaya 工单系统后端：用户/管理员工单接口、状态机、幂等、最低余额门槛（默认 20 元，`0` 关闭）与每日新建上限（默认 1 条，`0` 不限）、已读水位、图片附件（5 MiB/张、每消息 4 张、PNG/JPEG/WebP/GIF）、管理员撤回消息与管理员主动建单。
- 新增迁移 `255_support_tickets.sql`、`256_support_ticket_attachments.sql`、`257_ticket_email_outbox.sql`，使用独立 `ticket_email_outbox` 表存储工单通知邮件任务，支持 5 秒轮询/唤醒、60 秒租约、指数退避（最长 1 小时）与 `last_error` 记录。
- 通知邮件新增 `ticket.reply`、`ticket.admin_notify` 事件与官方中英文模板；修复上游用户新建/回复消息被 `EmailConversation` 边界校验拒绝、导致管理员通知邮件不发送的问题。
- 后台设置新增 `ticket_admin_email`、`ticket_min_balance`、`ticket_daily_limit` 字段与校验、审计；工单写接口请求体不再写入操作审计日志。
- 按单租户裁剪分站逻辑：不建分站表/列，管理员 `scope` 仅接受空或 `main`。

### 工单系统（前端与管理端）

- 新增用户端工单工作台 `/tickets`：工单列表/详情、状态筛选、新建与回复、图片附件（5 MiB/4 张、粘贴/拖拽/灯箱预览）、Markdown 安全渲染、已读/未读与侧栏未读 badge、余额门槛提示与充值跳转。
- 新增管理端工单收件箱 `/admin/tickets`：复用用户端工作台，支持查看申请人信息、撤回管理员回复、按状态/优先级/分类筛选，以及保留“主动联系用户建单”（用户搜索 + 图片附件 + 自动选中新工单）；按单租户裁剪分站 scope/分站筛选/分站锁定 UI，裁剪 vendor status 提示。
- 管理后台设置页新增“工单发起限制”（最低余额默认 20 元、每日新建默认 1 条，`0` 关闭/不限）与 SMTP 区“工单通知管理员邮箱”（为空回退首个管理员）；关闭邮箱验证时仍可配置 SMTP 与工单通知邮箱。
- 通知邮件模板编辑器新增 `support` 分类及 `ticket.reply`、`ticket.admin_notify` 事件的中英文展示、占位符与预览支持；管理后台 Dashboard 新增工单收件箱快捷入口。
- 新增 `tickets.css` / `admin-tickets.css` 与 `--signal-*` 主题映射、`tickets.*` 中英文文案、用户/管理员路由与侧栏入口、未读通知 store；补齐 Markdown 净化与 ticket 余额错误本地化。

## [v1.0.1](https://github.com/jinpanda11/sub2api/releases/tag/v1.0.1) — 2026-12-25

### 无限画布

- 无限画布改为默认同源内置：Infinite Canvas 纯 Web 构建产物随 Sub2API 二进制和镜像一起打包，由后端在 `/canvas/` 同源托管，SPA 新增 `/infinite-canvas` 页面以 iframe 嵌入，默认无需独立子域名、额外容器或 Nginx 反代即可使用。
- `server.canvas_url` / `SERVER_CANVAS_URL` 默认改为 `/canvas`，设为 `off` 可关闭入口；仍支持配置外部 URL 覆盖。保留 `INFINITE_CANVAS_STATIC_DIR` 和 `INFINITE_CANVAS_UPSTREAM` 作为可选覆盖方式。
- `/canvas/` 响应放开同源 iframe 所需的 `X-Frame-Options: SAMEORIGIN` 和 CSP `frame-ancestors 'self'`；画布页面改为从当前页面 origin 获取网关地址，直接调用同源 `/v1`。
- Infinite Canvas fork 支持以 `/canvas/` 子路径构建（路由 basename、静态资源 base 修正），并移除内联主题脚本以兼容 Sub2API CSP；`SUB2API_PARENT_ORIGIN` 默认改为当前页面 origin。
- 同步 kiss-kedaya 的 AI 工具开关模块：新增 `ai_tools_enabled` 设置（管理员后台「设置 → 功能开关 → AI 工具」，默认开启）。关闭后隐藏侧栏（无限画布、批量生图）和仪表盘快捷入口，直接访问 `/infinite-canvas`、`/batch-image` 自动重定向到仪表盘，后端 `/canvas/` 返回未安装（404）；`GET /api/v1/settings/public` 和 SSR 注入同步返回该开关。

### 智能路由

- 同步 kiss-kedaya 智能路由核心：API Key 可绑定跨平台候选分组，网关按模型与协议过滤适配分组；选组综合分组倍率、用户倍率、渠道质量（成功率、缓存率、TTFT）、优先级、实时健康冷却/半开探测与会话粘性排序，当前组不可用时按顺序兜底并记录请求级失败组。
- 新增 `api_key_routes.go`、`group_route_plan.go`、`group_route_quality.go`、`group_route_health.go`、`key_route_selection.go`，以及路由绑定缓存 `RouteGroupBindingCache`、渠道质量行 `RouteQualityRows` / `RouteGroupQualityCache`；转发成功后结算路由健康，选组失败记录健康与请求级失败。
- API Key 的 `route_mode`、`route_group_count`、`is_smart_routing` 通过 DTO 输出；前端 Key 创建/编辑支持跨平台候选分组添加、排序与移除，并同步中英文说明。
- 智能路由请求上下文动态跟随实际选中分组：`ctxkey.Group` 与计费分组使用实际服务分组；切换分组时同步渠道映射、利润控制门、订阅绑定与分组计费资格复检，并在组间切换时释放旧分组的余额在途预留、按新分组重新登记/取消。已覆盖 Gateway Messages（含 Gemini 分支）/Chat Completions/Responses/CountTokens、OpenAI Responses/Messages/Chat Completions/Embeddings/Images/AlphaSearch/CountTokens、Gemini v1beta/Interactions/CachedContents 创建、SystemOne、Web Search、Grok Media/Voice/Realtime、Live 及 Responses WebSocket。
- 复合分组（composite）作为入口分组保持既有路由决策，智能路由不会把流量切入或切出 composite 候选分组，避免复用入口解析出的目标平台/请求体。
- 分组生命周期与路由绑定缓存：用户分组迁移或分组删除清空时同步更新 `api_key_route_groups`；智能路由主分组失效时提升下一个候选分组，仅剩一个分组时自动停用智能路由。API Key 更新/删除或分组迁移/删除时主动清理 `route_group:*` 会话绑定，避免移除后重新加入分组时命中旧绑定。
- 当前已完成编译、相关 Go 包与前端测试；真实浏览器/生产环境端到端联调及数据库集成测试仍需补做。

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
