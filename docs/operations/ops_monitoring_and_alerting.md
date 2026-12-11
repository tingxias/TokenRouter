# 运维监控与告警

本文记录 Ops 的信号采集、实时与历史查询、告警评估、计划报告、健康诊断及发布查询。它是[可观测性与数据生命周期](observability_and_data_lifecycle.md)下的专题文档；Usage 结算、预聚合和备份策略见各自文档。

## 章节导航

- [信号流水线](#ops_signal_pipeline)：指标、错误与系统日志的采集与退避规则。
- [实时与历史查询](#实时与历史查询)：dashboard、错误详情与 QPS WebSocket 的查询口径。
- [告警评估](#告警评估)：告警规则、静默与通知投递边界。
- [运维通知中心](#ops_notification_center)：运维事件路由、邮件和飞书卡片渠道及凭据保护。
- [飞书群机器人通知](#feishu_alert_notifications)：飞书卡片格式、旧配置兼容与失败边界。
- [计划报告](#计划报告)：日报、周报、Cron 防重与生命周期。
- [健康与失效](#健康与失效)：排查面板为空、漏报或后台任务故障。
- [发布查询与维护命令](#ops_release_and_maintenance)：版本检查、更新日志展示与历史拒绝日志清理。

<a id="ops_signal_pipeline"></a>
## 信号流水线

模块分工：`ops` 拥有观测规则与运行实例，`ops/postgres` 和 `ops/rediscache` 负责查询与锁缓存，`ops/provider` 采集主机、cgroup、连接池与发布信息，`ops/httpapi` 提供管理和实时协议。

- 信号隔离：请求错误、单次上游 attempt 错误、入口拒绝、系统日志、并发、提供商可用性、实时流量和系统指标各自使用独立仓储与有界队列。一次最终客户端失败可能对应多个上游 attempt 错误，一次本地拒绝可能无上游 attempt，各类计数不可互代。
- 周期指标采集：`OpsMetricsCollector` 在 Ops 与 monitoring 开关均开启时周期采集数据库、Redis、主机/容器、提供商负载及运行时指标，执行前竞争 Redis 任务锁（必要路径用 PostgreSQL advisory lock），结果写入 job heartbeat、耗时与错误。
- 队列拥塞与退避：日志 sink 和请求/错误采集队列满时按各自策略丢弃并累计 `dropped` 与健康计数，不阻塞网关转发。审计与系统日志 sink 多次 Start 合并生效、Stop 后不可重开。系统日志写库失败按 2 秒起、上限 60 秒指数退避，退避期间批次计入 `dropped` 且不访问数据库，成功后立即清零。
- 脱敏与关联：敏感字段在落库前脱敏，按 request ID、平台、分组、提供商和 endpoint 关联。

## 实时与历史查询

- 时间窗口：概览、错误列表和请求明细弹窗共用当前时间范围；自定义范围使用半开区间 `[start_time, end_time)`，缺任一端时回退 `1h`（不向后端传字面量 `custom`）。
- 错误详情按摘要、请求信息、上游尝试、原始响应排列。摘要优先取上游消息，HTML 或无消息的 JSON 只标明格式。原始响应默认折叠，相同内容合并并保留来源标签。关联上游尝试按时间升序分页，单页失败可重试。
- QPS WebSocket：仅作短窗口实时展示（需管理员鉴权，非长期审计数据源），按需采样并在空闲 30 秒后停止；HTTP 适配层校验 Origin、可信代理、关闭码与写超时。
- 平台与历史口径：实时分组指标汇总组内符合筛选的提供商（单提供商可计入多分组），不返回分组平台；历史记录读取保存时的平台快照，未选定提供商归为 `unknown`。历史 dashboard 按配置走预聚合或原始表，覆盖不足自动回退原始表，详见[使用记录与运维预聚合](pre_aggregation.md)。
- 面板为空排查：依次区分 monitoring 关闭、筛选条件、采集丢弃、聚合覆盖不足、查询超时与真实无流量。

### 错误状态码

| 字段 | 记录来源 | 查询与展示 |
| --- | --- | --- |
| 客户端 HTTP 状态 | 网关实际发出的 HTTP 响应头 | 错误列表、详情和按请求 ID 查询共用这一口径。SSE 已提交 200 后发生错误，客户端状态仍为 200。WebSocket 消息没有单独的 HTTP 响应。 |
| 逻辑错误码 | 网关按响应或流内错误分类 | 用于 SLA 和常规错误列表准入。按请求 ID 查询可同时返回客户端 200 和逻辑 400。 |
| 上游 HTTP 状态 | 最终提供商本次请求的响应头 | 本地错误、连接失败和原生 WebSocket 消息缺少上游 HTTP 响应时显示「—」。凭证获取失败保留显式 0。WebSocket 转 HTTP 时，记录对应 HTTP 请求的实测状态。 |

客户端与上游状态可独立筛选和排序。上游状态为空时排在末尾。「其他」分别排除对应菜单列出的状态，包括客户端 200 和上游 0。

旧写入端缺少客户端实测值时，查询回退到留存的逻辑码。管理员和普通用户都能在流式错误列表和详情看到来源提示。旧版上游 `cyber_policy` 记录可按 `upstream_http` 来源恢复当时留存的状态。历史 SSE 记录若只保存了推断值，迁移无法还原原始响应头。

## 告警评估

- 评估流程：告警规则包含 `enabled`、metric type、operator、threshold、window、sustained minutes、scope/filter 和通知开关。评估器竞争任务锁周期运行，连续超阈值达到持续时间后创建或更新 active 事件，恢复后关闭或标为 resolved。
- 静默与通知：静默仅在匹配范围与时间窗口内抑制运维通知和动作，不影响原始指标采集。规则通知开关只启用或关闭告警事件；通知中心按事件订阅、渠道启用状态和最低严重级别选择投递目标。邮件投递受全局与运行时限流约束，发送失败写入 heartbeat 与日志且不标为已送达。历史配置投影阶段仍按原邮件/飞书规则开关限制渠道。
- 监控跳过边界：错误规则的 `skip_monitoring` 仅跳过指定客户端错误的常规监控记录；`skip_sla` 保留监控记录，但将错误标记为 `is_business_limited` 以跳过 SLA 与错误率统计。两者均不影响健康、访问、计费与安全审计，详见[网关错误响应策略](../interfaces/gateway_error_policy.md)。

<a id="ops_notification_center"></a>
## 运维通知中心

- 职责边界：Ops 通知中心管理运维事件与投递渠道，不负责用户通知。告警规则阈值、静默和通知启用开关仍由告警规则管理；报告开关和 Cron 仍由报告设置管理；提供商配额总开关和各提供商钱包阈值仍由原业务设置管理。
- 当前运维事件：`ops.alert`、`ops.report`、`provider.quota_alert`、`provider.upstream_balance_low` 和 `payment.lifecycle`。支付生命周期事件覆盖支付成功、处理中、取消、失败、过期、履约完成或失败，以及退款申请、处理中、待确认、成功和失败。事件在对应状态写入成功后产生，投递不会改变订单或权益处理结果。原 `payment.order_paid` 订阅会自动映射到新的生命周期事件。管理界面固定提供一个邮件渠道和一个飞书渠道，渠道名称不可编辑；邮件渠道支持多个收件人，事件订阅和告警最低级别统一配置，符合规则的通知发送到所有已启用且配置完成的渠道。
- 邮件地址：渠道可直接配置收件人。首次保存前，邮件渠道可使用旧事件收件人作为兼容回退；保存后，收件人留空的渠道不会发送。用户侧验证码、充值成功、余额和订阅邮件仍由用户通知服务按原逻辑发送；管理员可订阅 `payment.lifecycle` 接收支付与退款状态通知。
- 保存与迁移：首次读取时，中心把旧告警/报告收件人、飞书告警机器人和提供商限额邮箱投影为可编辑渠道；历史渠道的事件订阅会合并为统一规则，告警最低级别取已订阅告警的较宽松设置。若历史配置含多个邮件渠道，收件人会合并；飞书保留当前展示的配置，其余飞书 Webhook 在保存时移除。保存后以一份邮件和一份飞书渠道清单为准，事件来源的通知开关不再限制已配置的渠道类型。提供商钱包配置中的 `recipient_email` 仅作为兼容回退字段，管理员不必逐个提供商配置邮箱。
- 失败边界：邮件和飞书分别尝试，单个渠道失败不阻止其他渠道；发送失败记录在现有任务诊断中，不回滚告警、报告、配额、支付或退款状态，也不自动重试。支付事件异步投递，来源流程决定何时生成事件，中心不创建额外的阈值或调度。
- API：`GET /api/v1/admin/ops/notification-center/config` 读取渠道，`PUT /api/v1/admin/ops/notification-center/config` 替换完整清单，`POST /api/v1/admin/ops/notification-center/test` 发送单渠道测试消息。

<a id="feishu_alert_notifications"></a>
### 飞书群机器人通知

- 用途范围：Webhook 只发送 Ops 运维通知中心中的运维事件，不替换用户验证码、充值、订单或其他用户业务通知的邮件渠道。
- 消息形式：发送 Feishu `interactive` 静态卡片，包含标题、摘要和只读字段，没有按钮、回调或双向交互。
- 配置入口：管理员在「系统设置 → 运维通知」中维护邮件和飞书渠道，填写群机器人 Webhook 地址、可选签名密钥并选择事件与告警最低级别；修改通过系统设置统一的未保存提示、保存和放弃操作提交。测试消息使用已保存的渠道配置。告警阈值、静默和通知启用开关仍在 Ops 告警设置中管理。
- 凭据保护：配置读取只返回“已配置”状态，不回显 Webhook 地址或签名密钥。空白凭据更新保留原值；显式勾选清除后才删除。服务端仅接受 HTTPS 的 `open.feishu.cn` 群机器人地址。
- 触发规则：只有新建的 firing 事件会尝试告警通知；渠道订阅和最低严重级别参与筛选，运行时静默仍会抑制本次告警。该通道不更新邮件的 `email_sent` 状态。
- 失败边界：每个匹配事件执行一次 Webhook 尝试；网络、HTTP 或平台拒绝不回显凭据、不自动重试。兼容的旧飞书设置在首次保存通知中心配置前仍可读取；新配置保存后由通知中心管理。

## 计划报告

- 调度与防重：支持日报、周报、错误摘要与提供商健康报告，使用应用配置时区的 5 字段分钟级 Cron，通过 Redis 任务锁与 last-run key 防重发。
- 配置校验：报告开关、Cron 与阈值存数据库运行设置，渠道和事件订阅存运维通知中心；严格校验结构字段（旧 `report.account_health_*` 返回 400，须使用 `report.provider_health_*`）。
- 边界与启停：Ops 负责报告触发和内容生成，中心按订阅投递邮件模板或飞书卡片，具体投递见[通知与邮件投递](../domains/notification_delivery.md)（失败不回滚业务）。报告仅作观测摘要，不可作为计费、SLA 赔付或自动恢复依据。停止时等待在途采样、聚合与 cron（含 Reload 遗留任务）结束，受总关闭预算约束，见[启动与关闭](../architecture/system_architecture.md#startup_and_shutdown)。

## 健康与失效

- 关闭 Ops 硬开关会停止采集、查询与后台评估，网关转发、认证与计费不受影响。
- 监控后台任务需分别核对 collector、evaluator、report、aggregation、cleanup 的 heartbeat、leader lock、耗时与错误，不能只看进程存活。
- Retention 与 cleanup 仅清理观测数据，缺失历史观测不影响资金账本，但会降低诊断完整性。

<a id="ops_release_and_maintenance"></a>
## 发布查询与维护命令

- 版本检查缓存：`GET /api/v1/admin/system/check-updates` 查询 GitHub Release 并缓存 20 分钟（GitHub Token 可信范围见[部署指南](../guides/deployment/index.md#升级)）。`release_info.body` 原样保留完整 Markdown（含英文正文、中文 `<details>/<summary>` 折叠区与代码块），后端不拆分或渲染 HTML。
- 强制刷新与降级：`force=true` 跳过首次缓存查远端；远端失败时回退有效缓存并返回 `cached=true` 与 `warning`（不覆盖或续期缓存）。无可用缓存时最新版本回落当前版本、`has_update=false`、省略 `release_info` 并返回原因。
- 前端更新日志弹窗：桌面端顶栏版本菜单提供「查看更新日志」（移动端隐藏），直接读取浏览器 store 中的 `release_info` 净化渲染，不额外请求 GitHub；弹窗捕获 Tab 焦点，关闭后焦点回到版本徽标，阅读日志不触发升级或回退。
- 维护命令与替换：下载校验、二进制替换与系统操作锁归 `ops/maintenance`，进程退出统一由 `app/lifecycle` 执行。`cleanup-ingress-reject-logs` 使用精简引导清理 `ingress-reject-v1` 分析事件，默认 dry-run，支持 `--before`、`--batch-size`、`--execute`。

相关文档：[可观测性与数据生命周期](observability_and_data_lifecycle.md)、[使用记录与运维预聚合](pre_aggregation.md)、[提供商维护](provider_maintenance.md)。
