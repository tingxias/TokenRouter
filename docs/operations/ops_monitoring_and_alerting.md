# 运维监控与告警

本文记录 Ops 的信号采集、实时与历史查询、告警评估、计划报告、健康诊断及发布查询。它是[可观测性与数据生命周期](observability_and_data_lifecycle.md)下的专题文档；Usage 结算、预聚合和备份策略见各自文档。

## 章节导航

- [信号流水线](#ops_signal_pipeline)：指标、错误与系统日志的采集与退避规则。
- [实时与历史查询](#实时与历史查询)：dashboard、错误详情与实时流量接口的查询口径。
- [流量速率](#traffic_rates)：QPS/TPS 的窗口、峰值、趋势与降级规则。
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
- 周期指标采集：在 Ops 与 monitoring 开关均开启时周期采集数据库、Redis、主机/容器、提供商负载及运行时指标，执行前竞争 Redis 任务锁（必要路径回退 PostgreSQL advisory lock），结果写入 job heartbeat、耗时与错误。
- 队列拥塞与退避：日志 sink 和请求/错误采集队列满时按各自策略丢弃并累计 `dropped` 与健康计数，不阻塞网关转发。审计与系统日志 sink 多次 Start 合并生效、Stop 后不可重开。系统日志写库失败按 2 秒起、上限 60 秒指数退避，退避期间批次计入 `dropped` 且不访问数据库，成功后立即清零。
- 脱敏与关联：敏感字段在落库前脱敏，按 request ID、平台、分组、提供商和 endpoint 关联。

## 实时与历史查询

- 时间窗口：概览、错误列表和请求明细弹窗共用当前时间范围；自定义范围使用半开区间 `[start_time, end_time)`，缺任一端时回退 `1h`（不向后端传字面量 `custom`）。
- 错误详情口径：摘要优先取上游错误消息，HTML 或无消息 JSON 仅标明格式；相同原始响应合并并保留来源标签；关联上游尝试按时间升序分页返回，支持单页独立重试。
- 实时流量查询：仅作短窗口实时展示（需管理员鉴权，非长期审计数据源），经 `GET /api/v1/admin/ops/realtime-traffic` 提供；原 `GET /api/v1/admin/ops/ws/qps` WebSocket 端点已下线。
- 平台与历史口径：实时分组指标汇总组内符合筛选的提供商（单提供商可计入多分组），不返回分组平台；历史记录读取保存时的平台快照，未选定提供商归为 `unknown`。历史 dashboard 按配置走预聚合或原始表，覆盖不足自动回退原始表，详见[使用记录与运维预聚合](pre_aggregation.md)。
- 面板为空排查：依次区分 monitoring 关闭、筛选条件、采集丢弃、聚合覆盖不足、查询超时与真实无流量。

<a id="traffic_rates"></a>
### 流量速率

运维 QPS 统计用户用量记录与最终失败请求（排除 count-token 探针），TPS 汇总用户请求的输入、输出、缓存创建与缓存读取 Token。单次请求的输出速度见[使用记录计时](../interfaces/http_api.md#response_errors)。

| 指标 | 计算范围 |
| --- | --- |
| 平均值 | 总量除以整个查询区间的秒数，包含空闲时段。历史概览以原始或组合查询的总量为准。 |
| 当前值与峰值 | 从查询终点向前按 60 秒分桶。当前值取最后一桶，峰值分别取各桶 QPS、TPS 的最大值。起始不足一分钟的部分按实际秒数计算。整个窗口不超过一分钟时三项相同。 |
| 吞吐与错误趋势 | 按 UTC 对齐 1 分钟、5 分钟或 1 小时，缺失桶补零。吞吐点仅按桶与查询区间重叠的秒数计算速率，覆盖不全时标记 `partial=true`。错误趋势保留计数。 |

- 实时卡片在同一条 SQL 中读取三项速率。历史概览的延迟、峰值独立降级。峰值查询超出预算时单独查询最后一分钟，`peak` 返回 `null`，报告显示 `-`。实测零保留为零。
- 概览、吞吐与错误趋势的组合快照缓存 30 秒并按键合并并发未命中。预设时间窗按桶粒度对齐 UTC 缓存键（查询仍用原区间），显式起止时间保留秒以下精度；键含解析后的查询模式与忽略状态码。各子查询可以看到不同提交时刻的数据。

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
- 当前运维事件包括 `ops.alert`、`ops.report`、`provider.quota_alert`、`provider.upstream_balance_low` 和 `payment.lifecycle`。
- 支付事件覆盖成功、处理中、取消、失败、过期、履约完成或失败，以及退款申请、处理中、待确认、成功和失败。事件在对应状态写入成功后产生，投递不会改变订单或权益处理结果。旧 `payment.order_paid` 订阅会映射到新的生命周期事件。
- 管理界面固定提供邮件和飞书渠道。邮件可配置多个收件人，事件订阅和告警最低级别统一设置，符合规则的通知发送到所有已启用且配置完成的渠道。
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

- 评估流程：告警规则包含 `enabled`、metric type、operator、threshold、window、sustained minutes、scope/filter 与通知动作。评估器竞争任务锁周期运行，连续超阈值达到持续时间后创建或更新 active 事件，恢复后关闭或标为 resolved。
- 静默与通知：静默仅在匹配范围与时间窗口内抑制通知与动作，不影响原始指标采集。邮件通知受全局与运行时限流约束，发送失败写入 heartbeat 与日志且不标为已送达。
- 监控跳过边界：`skip_monitoring` 跳过指定客户端错误的常规监控记录；`skip_sla` 保留记录但标为 `is_business_limited` 以排除出 SLA 与错误率。两者均不影响健康、访问、计费与安全审计（见[网关错误响应策略](../interfaces/gateway_error_policy.md)）。

## 计划报告

- 调度与防重：支持日报、周报、错误摘要与提供商健康报告，使用应用配置时区的 5 字段分钟级 Cron，通过 Redis 任务锁与 last-run key 防重发。
- 配置校验：报告开关、Cron 与阈值存数据库运行设置，渠道和事件订阅存运维通知中心；严格校验结构字段（旧 `report.account_health_*` 返回 400，须使用 `report.provider_health_*`）。
- 边界与启停：Ops 负责报告触发和内容生成，中心按订阅投递邮件模板或飞书卡片，具体投递见[通知与邮件投递](../domains/notification_delivery.md)（失败不回滚业务）。报告仅作观测摘要，不可作为计费、SLA 赔付或自动恢复依据。停止时等待在途采样、聚合与 cron（含 Reload 遗留任务）结束，受总关闭预算约束，见[启动与关闭](../architecture/system_architecture.md#startup_and_shutdown)。

- 配置校验：收件人、启用项与阈值存数据库运行设置，严格校验结构字段（旧 `report.account_health_*` 返回 400，须使用 `report.provider_health_*`）。
- 边界与职责：Ops 负责业务触发与变量组装，模板与 SMTP 投递归[通知与邮件投递](../domains/notification_delivery.md)（投递失败不回滚业务）；报告仅作观测摘要，不作计费、赔付或自动恢复依据。
- 停机排空：Ops 周期服务统一通过 `Start(ctx)`/`Stop(ctx)` 传播取消，停止时先取消在途任务再受停机上下文上限等待退出（见[启动与关闭](../architecture/system_architecture.md#startup_and_shutdown)）。

## 健康与失效

- 关闭 Ops 硬开关会停止采集、查询与后台评估，网关转发、认证与计费不受影响。
- 监控后台任务需分别核对 collector、evaluator、report、aggregation、cleanup 的 heartbeat、leader lock、耗时与错误，不能只看进程存活。
- Retention 与 cleanup 仅清理观测数据，缺失历史观测不影响资金账本，但会降低诊断完整性。

<a id="ops_release_and_maintenance"></a>
## 发布查询与维护命令

- 版本检查：`GET /api/v1/admin/system/check-updates` 查 GitHub Release 缓存 20 分钟（Token 见[部署指南](../guides/deployment/index.md#升级)）；`release_info.body` 保留原始 Markdown（含 `<details>`），后端不转 HTML。
- 强制刷新与更新日志：`force=true` 跳过缓存查远端，失败时回退有效缓存并返回 `cached=true` 与 `warning`（不续期）；无缓存时回落当前版本、`has_update=false` 并省略 `release_info`。管理端查阅更新日志直接复用该响应缓存净化展示，不额外请求 GitHub，也不触发升级或回退。
- 维护命令与替换：下载校验、二进制替换与系统操作锁归 `ops/maintenance`，进程退出由 `app/lifecycle` 执行。`cleanup-ingress-reject-logs` 清理 `ingress-reject-v1` 事件，默认 dry-run，支持 `--before`、`--batch-size`、`--execute`。

相关文档：[可观测性与数据生命周期](observability_and_data_lifecycle.md)、[使用记录与运维预聚合](pre_aggregation.md)、[提供商维护](provider_maintenance.md)。
