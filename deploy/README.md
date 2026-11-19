# New API 线路扩展部署

此目录从仓库根目录构建 `gateway/`，保留 New API 原生页面、API、计费和许可证；`extensions/` 在镜像内保持相对路径。生产默认使用 MySQL 8.4、Redis 7.4，镜像使用固定摘要。

## 初始化与启动

Windows PowerShell：

```powershell
.\deploy\Init-Environment.ps1
docker compose --env-file deploy/.env -f deploy/compose.yaml up -d --build
docker compose --env-file deploy/.env -f deploy/compose.yaml ps
```

Linux：

```sh
sh deploy/init-environment.sh
docker compose --env-file deploy/.env -f deploy/compose.yaml up -d --build
docker compose --env-file deploy/.env -f deploy/compose.yaml ps
```

初始化脚本生成随机数据库密码、Redis 密码和会话密钥，拒绝覆盖已有配置。实际 `.env` 不进入 Git。第一次打开 `http://127.0.0.1:3000`，按原生 New API 引导创建管理员。

默认只有网关绑定本机 3000 端口，数据库和 Redis 不映射到公网。服务器通过 HTTPS 反向代理访问时，将 `.env` 中 `SESSION_COOKIE_SECURE` 改为 `true`，将 `SESSION_COOKIE_TRUSTED_URL` 设为实际 HTTPS Origin，并将 `TRUSTED_PROXIES` 设为反向代理的实际地址/网段；随后重新创建网关容器。会话安全配置沿用上游实现。

`gateway_data`、`gateway_logs`、`mysql_data`、`redis_data` 为持久卷。停止容器使用 `docker compose ... stop`；升级前备份 MySQL 与配置，保留上一个镜像标签。不要使用 `down -v` 删除业务数据。

## 独立测试依赖

`compose.test.yaml` 是独立的测试依赖栈，不要当作生产 Compose 的 override。测试密码文件应与生产分开，并显式指定测试 project：

```powershell
.\deploy\Init-Environment.ps1 -OutputPath .\deploy\.env.test
docker compose -p newapi-fixtures --env-file deploy/.env.test -f deploy/compose.test.yaml up -d
docker compose -p newapi-fixtures --env-file deploy/.env.test -f deploy/compose.test.yaml ps
```

Linux 使用 `sh deploy/init-environment.sh deploy/.env.test` 生成同一格式。

| 服务 | 主机地址 | 容器网络地址 | 用途 |
| --- | --- | --- | --- |
| MySQL | `127.0.0.1:3307` | `mysql:3306` | 新建/升级迁移和业务回归 |
| PostgreSQL | `127.0.0.1:5433` | `postgres:5432` | 跨数据库兼容性回归 |
| Redis | `127.0.0.1:6380` | `redis:6379` | 缓存和并发调度回归 |
| Mailpit SMTP | `127.0.0.1:1026` | `mailpit:1025` | 捕获告警邮件，不发送到外部邮箱 |
| Mailpit 页面 | `http://127.0.0.1:8026` | `mailpit:8025` | 查看邮件正文与收件人 |

MySQL、PostgreSQL 的测试数据库与用户名均为 `newapi_test`。密码分别来自测试环境文件的 `MYSQL_PASSWORD` 和 `POSTGRES_PASSWORD`。SQLite 测试应使用独立临时文件。已有本地服务占用这些端口时，修改 `.env.test` 的 `TEST_*_PORT`，不要停止其他项目的数据库。

三数据库迁移验证应同时覆盖新建数据库、上游版本已有数据的升级、第二次启动幂等性及原有数据保留。仅容器健康或编译成功不能替代这些验证。

仓库中的 `scripts/test-databases.ps1` 可执行这套矩阵。提供独立测试密码文件、独立下载并核验的官方 rc.51 源码目录、Go 模块缓存目录和测试 Docker 网络，例如：

```powershell
.\scripts\test-databases.ps1 `
  -EnvironmentFile C:\private\newapi-test.env `
  -UpstreamDirectory C:\sources\new-api-v1.0.0-rc.51 `
  -PreviousExtensionDirectory C:\sources\newapi-lines-1 `
  -ModuleCache C:\cache\go\pkg\mod `
  -Network newapi-fixtures_default
```

密码文件使用 `.env.test` 格式。脚本为每次执行生成新的随机数据库名，分别测试新建和升级；升级种子由官方源码中的真实 `model.InitDB` / `model.InitLogDB` 产生，并保留 User、Channel、Token、Log 示例数据和全部原生索引快照。测试会验证配置 CAS、事务失败回滚、HTTP 历史回滚、日志查询、熔断/强制启用状态以及邮件队列在重启后的保留。MySQL 和 PostgreSQL 同时使用独立日志库。

矩阵还会写入超过 64 KiB 的配置、完整尝试日志、健康采样状态与告警说明，验证两次迁移/重启后完整读取；MySQL 额外模拟旧 `TEXT` 列向 `LONGTEXT` 升级、旧不区分大小写的状态表向 `utf8mb4_bin` 转换，确保模型 `ABC` 和 `abc` 的健康状态独立。模型名首尾空白会被明确拒绝，不会自动修剪。

执行日志、收据和包含连接凭据的临时 `.env` 文件保存在工作区外的测试产物目录；数据库保留以便检查，脚本不会清空或删除已有数据库。`-SkipCompile` 仅适用于确认源文件未变更时复用同一批测试二进制，正式验收应重新编译。

运行中的隔离服务还可用 `scripts/smoke-local.ps1` 做原生 HTTP 与真实 SMTP 验收。它要求 PowerShell 7，限定网关 `http://127.0.0.1:3001` 和 Mailpit `http://127.0.0.1:8026`，从工作区外的登录文件读取 `base_url`、`username`、`password`，不会打印密码或会话令牌：

```powershell
.\scripts\smoke-local.ps1 `
  -CredentialFile C:\private\admin-login.json `
  -ResultFile C:\private\http-smoke-receipt.json
```

该脚本验证未登录拒绝、原生登录、配置并发冲突与回滚、原生查询、增强日志 CSV，以及健康事件邮件通过 Mailpit 实际投递。结束后恢复原有线路配置和 SMTP 设置，保留明确标记且人工停用的虚拟验收渠道、变更历史与告警记录；不会请求真实上游或向外部邮箱发送邮件。

## 构建版本

- Go `1.26.11`（满足上游 `go 1.26.10`），Linux 默认 `amd64`；构建沿用上游 `CGO_ENABLED=0`、moejs PGO 配置。
- Bun `1.4.4`，使用 `bun.lock` 和 `--frozen-lockfile`。
- 本地依赖镜像实测版本：MySQL `8.4.11`、PostgreSQL `17.12`、Redis `7.4.11`、Mailpit `1.34.0`。

需要修改依赖下载代理时，仅在本次构建进程中配置，保留 `go.sum`、Go 校验数据库与 Bun 锁文件校验，不提交本机代理凭据。

## lines.2 诊断持久化和回滚

Compose 将补偿目录设为 `/data/diagnostic-spool`，随 `gateway_data` 卷持久化。默认容量 256 MiB、单记录预留 1 MiB；最多约 256 个同时在飞的增强请求，还需扣除待写文件。容量不足拒绝新增强请求，不能据此宣称已达到某个生产吞吐量。可通过 `LINE_DIAGNOSTIC_SPOOL_MAX_BYTES` 和 `LINE_DIAGNOSTIC_SPOOL_MAX_RECORD_BYTES` 调整，变更后重新创建网关。未配置目录时状态页明确显示补偿未启用。

迁移新增表和字段，并把 MySQL 的增强状态、请求、尝试表转为精确区分大小写的 `utf8mb4_bin`；大库应安排迁移窗口。只切换旧镜像不是完整数据回滚：启用局部规则后旧程序可能无法解释新状态键，需使用升级前的数据库与配置备份配合旧镜像恢复。

保留策略默认关闭，建议详情 30 天、摘要 90 天；在管理界面预览删除数量后发布启用。原生消费账务不参与删除。异步导出排队或生成期间会暂停清理，失败任务显示原因；完成文件 24 小时后到期。

上一扩展版迁移测试可以准备独立工作树：

```powershell
git worktree add --detach C:\sources\newapi-lines-1 4751e7ae2f5579ca076e5d1532a05ded5b938608
```

矩阵默认包含 SQLite/MySQL/PostgreSQL × 新建/官方升级/上一扩展版升级 9 个场景。`-Engines mysql` 可针对 MySQL 重跑，不能将单数据库通过写成全部通过。每次生成的隔离测试库会保留；大量保留的测试 schema 会增加测试 MySQL 内存开销，需监控资源，避免同时运行多套矩阵。本轮本机测试 MySQL 内存上限由 1 GiB 调为 2 GiB，随后串行完成验证；这不是对雨云服务器容量的结论。

只读本机升级核对：

```powershell
.\scripts\verify-local-readonly.ps1 -LoginFile C:\private\admin-login.json -ArtifactDirectory C:\private\newapi-upgrade-check -Mode Baseline
# 完成备份及镜像替换后
.\scripts\verify-local-readonly.ps1 -LoginFile C:\private\admin-login.json -ArtifactDirectory C:\private\newapi-upgrade-check -Mode Compare
```

该脚本固定访问本机 3001，除管理员登录外仅执行 GET；不修改配置、创建渠道、测试模型或发送邮件。它核对路由、原有策略、渠道摘要、账户余额/用量摘要和版本号，并检查新增管理接口。输出不含密钥、密码和会话。
