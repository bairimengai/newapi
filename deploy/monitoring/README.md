# 运行监控

这是 Linux / Docker Compose 的可选独立监控栈。Prometheus 保留 15 天、最多 2 GB；Grafana、Alertmanager、主机采集器有独立数据卷和资源上限。默认所有可访问端口只绑定服务器回环地址。

## 启用

在仓库根目录执行（不输出密钥）：

```sh
python3 deploy/monitoring/prepare.py /opt/newapi-test/monitor-secrets
# 在 monitoring.env 填写 MONITOR_RECIPIENTS，逗号分隔；继续使用原生已配置 SMTP。
docker compose --env-file /opt/newapi-test/.env --env-file /opt/newapi-test/monitor-secrets/monitoring.env -f deploy/compose.yaml -f deploy/compose.monitoring.yaml --profile monitoring up -d
```

雨云需同时加 `-f deploy/compose.rainyun-test.yaml`，将 monitoring overlay 放最后。开启监听需要更新网关容器，勿只启动监控容器。复制部署目录时保留 `monitoring/` 的相对位置。跨主机部署需私网 TLS 或认证隧道；不要将网关 9100、Prometheus 或 Alertmanager 发布到公网。

单实例监控只抓取 `new-api`，不会因未部署的节点产生告警。集群需组合下面四份文件，给第二网关和控制服务开启私网指标端口，并切换到三节点采集配置：

```sh
docker compose --env-file /opt/newapi-test/.env --env-file /opt/newapi-test/monitor-secrets/monitoring.env -f deploy/compose.yaml -f deploy/compose.cluster.yaml -f deploy/compose.monitoring.yaml -f deploy/compose.cluster-monitoring.yaml --profile monitoring up -d
```

如启用第二控制服务，在上述命令追加 `-f deploy/compose.control-ha-monitoring.yaml --profile control-ha`（放在 `up -d` 前），采集目标同步扩展为四节点。不要只增加采集目标而不启动对应节点。Docker Desktop 测试时可能不支持根挂载的 `rslave` 传播，可在仅本地覆盖文件将 node-exporter 挂载改为 `/:/host:ro`；这时采集的是 Docker Linux 虚拟机，而不是 Windows 主机。

SSH 转发 `3100:127.0.0.1:3100` 后访问 Grafana；用户名默认 `monitoradmin`，密码在外部 `grafana-password` 文件。预置 New API 面板包括调度 P95、排队、数据库、进程内存、诊断补偿、邮件、探测预算和容量。告警门槛在 `rules.yml`，先观察实际负载再调整。

## 邮件与网关整体故障

默认 Alertmanager webhook 通过内网专用令牌调用网关 `/alerts`，使用**实时原生 SMTP 配置**，收件人只来自服务启动时的白名单。正文只包含预定义运维事件，不接受外部指定收件人、URL 或任意邮件正文。它不操作渠道，失败返回 5xx，交给 Alertmanager 重试；SMTP 成功仅表示服务器接受，可能重复。**网关进程整体关闭时，这个桥接入口也会关闭，邮件需待网关恢复。**

要在网关整体故障时立即发信，使用同一个现有 SMTP 账号配置 Alertmanager 独立发送：将原生 SMTP 参数导出到服务器受保护目录的 JSON（不得提交 Git），执行：

```sh
python3 deploy/monitoring/configure-smtp.py /opt/newapi-test/monitor-secrets/native-smtp.json /opt/newapi-test/monitor-secrets/alertmanager.yml --recipients ops@example.com
# monitoring.env 新增：
# ALERTMANAGER_CONFIG_FILE=/opt/newapi-test/monitor-secrets/alertmanager.yml
```

生成器要求现有邮箱提供 STARTTLS 端点，防止明文凭据传输；使用强制 LOGIN 或仅隐式 TLS 的原生配置仍可用默认桥接，需取得同账号兼容端点后启用独立发送。配置文件包含 SMTP 密码，父目录必须 0700，挂载文件只读。邮箱密码修改后重新生成新文件并更新挂载。脚本只生成配置，不发送测试邮件。不需要购买新邮件服务。

## 容量口径

主数据库容量：MySQL 为 information_schema 已分配表/索引统计，PostgreSQL 为主数据库物理大小，SQLite 为已分配页（不含 WAL）；权限不足显示不可用。独立原生日志库不包括在这个指标中。

诊断大小是最近最多 200 条请求和 200 条尝试的大字段字节数加每行 512 字节固定估值，再按平均值乘记录数，包含请求原始诊断 payload 字节数；查询只读取长度，避免把大正文加载到内存，**不含索引、其他表或文件系统开销**。小时样本保留 90 天，观察至少一小时后才显示净增长与 30 天线性估算；负增长包含清理，预计占用最低为零。它不是精准账单、磁盘容量承诺或保留期预测。

## 验证（全部开发完成后执行）

```sh
docker compose --env-file /opt/newapi-test/.env --env-file /opt/newapi-test/monitor-secrets/monitoring.env -f deploy/compose.yaml -f deploy/compose.monitoring.yaml --profile monitoring config --quiet
docker compose --env-file /opt/newapi-test/.env --env-file /opt/newapi-test/monitor-secrets/monitoring.env -f deploy/compose.yaml -f deploy/compose.monitoring.yaml --profile monitoring run --rm --entrypoint /bin/promtool prometheus check config /etc/prometheus/prometheus.yml
docker compose --env-file /opt/newapi-test/.env --env-file /opt/newapi-test/monitor-secrets/monitoring.env -f deploy/compose.yaml -f deploy/compose.monitoring.yaml --profile monitoring run --rm --entrypoint /bin/amtool alertmanager check-config /etc/alertmanager/alertmanager.yml
```

随后确认 targets 全部 UP、面板指标有数据、未授权 9100 请求为 401；使用隔离邮箱验证 firing/resolved 与 SMTP 故障重试。进行数据库故障、队列积压、空间阈值和网关整体停止的隔离演练。不能以配置检查代替真实送达和故障验收。

集群中 `newapi_line_admission_global=1` 时，并发与排队来自共享协调表，各网关暴露同一全局值，查询应按节点查看或取 `max`，不能跨节点求和。选择耗时和补偿队列仍属于各节点本地指标。探测费用指标表示当日已预占或已核实供应商金额；未经账单核实的预占不代表供应商已经扣费。

配置参考：[Prometheus configuration](https://prometheus.io/docs/prometheus/latest/configuration/configuration/)、[Alertmanager configuration](https://prometheus.io/docs/alerting/latest/configuration/)。镜像固定到核对过的官方发布版本（2026-11-19），正式发布记录镜像 digest。

鉴权参考：[OWASP Authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)。该监听器不建立登录会话；最小权限随机服务令牌、恒时摘要比较、请求体/并发/邮件速率上限、无秘密日志、收件人白名单由服务端执行。不宣称已经通过完整 ASVS 审计。
