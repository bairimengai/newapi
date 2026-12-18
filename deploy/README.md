# New API 线路扩展部署

此目录从仓库根目录构建 `gateway/`，保留 New API 原生页面、API、计费和许可证；`extensions/` 在镜像内保持相对路径。生产默认使用 MySQL 8.4、Redis 7.4，镜像使用固定摘要。

源码版本见 [gateway/VERSION](../gateway/VERSION)。本文说明部署与升级方法，源码版本不代表已部署。历史验收见 [构筑记录](../docs/build-v1.5.md)。

## 发布到 GitHub Container Registry

[Publish New API to GHCR](../.github/workflows/publish-image.yml) 在 GitHub Actions 中从仓库根目录构建 `deploy/Dockerfile`。合并 PR 或推送普通分支不会发版。发布使用工作流自带的 `GITHUB_TOKEN` 和 `packages: write` 权限，不需要配置 Docker Hub 账号。

| 触发方式 | 镜像标签 |
| --- | --- |
| 在包含工作流的提交上推送版本标签，例如 `v1.2.3` 或 `v1.0.0-rc.51-lines.27.2` | 与 Git 标签相同，前后端版本一起更新 |
| 在 **Actions → Publish New API to GHCR → Run workflow** 选择分支并运行 | `sha-<提交前12位>`，前后端版本在 `gateway/VERSION` 后附加该标识 |

例如，先检查刚合并的目标提交，再选择一个尚未使用的版本号。以下命令在仓库根目录执行。

```sh
git fetch origin codex/newapi-line-manager
git log -1 --oneline origin/codex/newapi-line-manager
git tag v1.0.0-rc.51-lines.27.2 origin/codex/newapi-line-manager
git push origin refs/tags/v1.0.0-rc.51-lines.27.2
```

工作流在原生 Linux AMD64 和 ARM64 上分别构建，运行 `--version` 验证两个镜像。两项都通过后才发布统一标签。在运行摘要中可复制镜像地址和摘要。工作流不会更新 `latest`，也不会自动部署服务器。

首次发布后请在仓库的 **Packages** 检查可见性。私有包需要在拉取端用具有该包读取权限的账号和带 `read:packages` 的经典个人访问令牌登录 `ghcr.io`。若仓库已有同名包，请在包设置中为本仓库授予 Actions 写权限。

单实例升级时，备份数据并将 `deploy/.env` 中的 `NEWAPI_IMAGE` 改为运行摘要中的值，例如 `ghcr.io/bairimengai/newapi:v1.0.0-rc.51-lines.27.2`。确认数据库和 Redis 已运行后只更新网关。回退时换回上一个可用镜像并重复这些命令。

```sh
docker compose --env-file deploy/.env -f deploy/compose.yaml pull new-api
docker compose --env-file deploy/.env -f deploy/compose.yaml up -d --no-build --no-deps new-api
docker compose --env-file deploy/.env -f deploy/compose.yaml ps new-api
```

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

业务邮件继续复用数据库中已有的原生 New API SMTP 设置。线路管理只配置通知事件、收件组、合并和限频，不引入云邮件供应商、不复制邮箱密码，也不因保存订阅发送测试邮件。已有部署升级时保留原生 SMTP 配置；外部真实投递仍需单独验收。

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
  -PreviousExtensionDirectory C:\sources\newapi-lines-2 `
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

## lines.3 运行控制、诊断持久化和回滚

配置页新增请求执行限制：首响应、单次尝试、流式空闲超时，带 20% 抖动的重试退避，以及按渠道的并发、排队容量和排队超时。仍遵守 `Retry-After` 和请求总截止时间；这些限制作用于单个网关进程内的增强调度，不构成多实例全局限流。已经向客户端发送响应后不换线重放。

恢复配置可设置冷却和探测间隔。对受自动处罚的目标进行检测或恢复探测时，有一个可用候选返回有效回复，该目标即可恢复。用户请求的最低输出门槛仅用于评估用户请求。手动停用须由管理员解除。运维页支持批量检测或恢复、暂停/继续/取消、任务与尝试分页、每日预算和未知用量人工核对。批次取消不抹去在途用量；核对必须有已核实的 token 总数和原因。无法证明供应商费用上限时，正数费用预算会阻止探测，不能宣称严格费用封顶。

恢复调度按任务切片，每个任务每轮最多执行一次探测，手动批次轮换后为自动恢复保留执行机会。任务之间通过毫秒级下次执行时间等待间隔，不占着工作协程休眠；未完成任务保持排队，重启保留排队任务和未知预算占用。单次探测仍受配置超时限制，最长可达 300 秒，因此切片调度不保证所有任务绝对准点开始。

Compose 将补偿目录设为 `/data/diagnostic-spool`，随 `gateway_data` 卷持久化。默认容量 256 MiB、单记录预留 1 MiB；最多约 256 个同时在飞的增强请求，还需扣除待写文件。容量不足拒绝新增强请求，不能据此宣称已达到某个生产吞吐量。可通过 `LINE_DIAGNOSTIC_SPOOL_MAX_BYTES` 和 `LINE_DIAGNOSTIC_SPOOL_MAX_RECORD_BYTES` 调整，变更后重新创建网关。未配置目录时状态页明确显示补偿未启用。

尝试开始与完成增量写入诊断；重启后无法确认完成的尝试保留为未知，不计作已证实失败。坏补偿记录进入隔离区，运维页可查询、记录原因并重试原始记录；格式损坏或身份冲突仍会被拒绝，不允许通过界面改写证据。补偿只恢复诊断，不重复推理、计费或健康采样。积压、失败、隔离和重放计数跨重启保留，持久化失败会明确显示。

迁移新增表和字段，并把 MySQL 的增强状态、请求、尝试表转为精确区分大小写的 `utf8mb4_bin`；大库应安排迁移窗口。只切换旧镜像不是完整数据回滚：启用局部规则后旧程序可能无法解释新状态键，需使用升级前的数据库与配置备份配合旧镜像恢复。

保留策略默认关闭，建议请求详情 30 天、摘要 90 天；另提供探测任务、通知事故、健康窗口和维护历史四类独立保留期，这四项的 `0`/缺省值表示长期保留。先预览各类影响数量，再发布启用；有未知预算占用的探测、仍待投递或未解决的活跃事故会保留。原生消费账务、配置版本和当前健康状态不参与删除。通知归档和探测详情过期会明确标记，过期事故不可人工重发。

异步导出排队或生成期间暂停清理；结果落库失败造成工作租约过期时，任务可重新排队，只重做只读导出，最多三次尝试后明确失败。完成文件 24 小时到期。不要将租约回收理解为重新调用模型或补扣费用。

管理鉴权下的 `GET /api/line-manager/metrics` 返回 Prometheus 文本，包含选择耗时直方图、受限渠道进行中/排队调用数、准入拒绝、补偿积压/字节/最老记录年龄及丢失计数。运维诊断在数据库暂不可用时仍可展示磁盘补偿状态；这些基本指标不等于完整监控平台或生产性能验收。

上一扩展版迁移测试可以准备独立工作树：

```powershell
git worktree add --detach C:\sources\newapi-lines-2 5cbe8bdf4ffb613f4104e3955da4ea0b96998908
```

矩阵默认包含 SQLite/MySQL/PostgreSQL × 新建/官方升级/上一扩展版升级 9 个场景。`-Engines mysql` 可针对 MySQL 重跑，不能将单数据库通过写成全部通过。每次生成的隔离测试库会保留；大量保留的测试 schema 会增加测试 MySQL 内存开销，需监控资源，避免同时运行多套矩阵。本轮结果必须另行记录，不能引用旧矩阵来宣称 lines.3 已验收。

只读本机升级核对：

```powershell
.\scripts\verify-local-readonly.ps1 -LoginFile C:\private\admin-login.json -ArtifactDirectory C:\private\newapi-upgrade-check -Mode Baseline
# 完成备份及镜像替换后
.\scripts\verify-local-readonly.ps1 -LoginFile C:\private\admin-login.json -ArtifactDirectory C:\private\newapi-upgrade-check -Mode Compare
```

该脚本固定访问本机 3001，除管理员登录外仅执行 GET；不修改配置、创建渠道、测试模型或发送邮件。它核对路由、原有策略、渠道摘要、账户余额/用量摘要和配置版本号。恢复规则显式保护原有九个字段，新增覆盖/冷却/间隔字段不引起误报；旧字段改变仍会被发现。任务列表兼容旧数组及分页响应，Compare 检查批次、尝试、预算、隔离区、通知和 Prometheus 等只读接口的响应结构。产物目录必须位于仓库外，输出不含密钥、密码和会话。

## lines.2 历史验收背景

lines.2 曾完成本机三库九场景矩阵与升级前后只读核对，详情及镜像摘要保留在 [构筑记录](../docs/build-v1.5.md) 的历史章节。该轮本机测试 MySQL 因并行矩阵与 1 GiB 内存限制出现写库超时，调整为 2 GiB 并串行重跑后通过；没有放宽应用数据库超时。这是旧版本、本机隔离测试的结论，不代表 lines.3、雨云容量或外部邮件/供应商验收。

lines.3 的上述记录属于历史版本。lines.4 已增加逐次权限复核、共享协调和有供应商约定依据的探测费用预留，当前验证见构筑记录；供应商实际账单不能由网关单方面保证。

## lines.4 多节点与监控

单实例继续用原 compose，不需要新增运行参数。多节点使用 `compose.yaml` + `compose.cluster.yaml`：一个独立 control 进程负责增强后台任务，两个 gateway 负责请求，MySQL 保存配置、健康状态、轮询游标、并发准入和租约。第二个 control 用 `control-ha` profile 启用。原生任务服务仍保留自己的数据库去重机制。

```sh
docker compose --env-file /private/newapi.env -f compose.yaml -f compose.cluster.yaml up -d
# 如需控制节点故障接管
docker compose --env-file /private/newapi.env -f compose.yaml -f compose.cluster.yaml --profile control-ha up -d
```

`LINE_MANAGER_CLUSTER_ID` 在同一个数据库内必须一致，`LINE_MANAGER_NODE_ID` 在每个进程间必须唯一。control 首先完成原生迁移；网关等待其健康后启动。控制节点采用数据库时间的 15 秒租约、每 3 秒续期；旧代次无法提交健康和任务变更。控制服务中断期间，网关继续读数据库中的已确认配置；协调数据库不可用时增强请求拒绝派发，不降级成不精确的本地轮询。

网关1沿用 `NEWAPI_PORT`，网关2使用 `NEWAPI_SECONDARY_PORT`（默认3002），均只绑定回环。反代示例见 `nginx.cluster.conf`；负载均衡层必须关闭推理请求重放，模型重试只由应用控制。进行中的请求保留配置快照，新配置用于新请求；管理页分别显示配置保存、各节点版本和在线网关加载确认。

每个进程使用独立诊断卷。停止节点后，未确认的日志保留“未知”，不重放推理或扣费；崩溃请求的准入名额保守保留至原请求截止时间。同一数据库持久记录 `standalone` 或 `cluster` 部署模式，双向禁止直接混用；等待心跳过期不会自动解锁模式。固定节点名重启仍需等旧心跳过期（最长约45秒），这是防止同名活跃实例抢占的保护。

首次切换已有单实例数据库到集群、或从集群退回单实例时，必须先停止**所有版本**的 standalone、gateway 和 control 进程并备份数据库。旧版本不识别模式锁，禁止与新版并存升级。然后在能访问同一数据库的管理环境中，从源代码 `gateway` 目录运行独立离线工具；`SQL_DSN`（SQLite 使用 `SQLITE_PATH`）通过私有环境传入，不写入命令、日志或仓库。下面的 `new_api` 必须替换为实际数据库名：

```sh
go run ../scripts/change-deployment-mode.go -engine mysql -database new_api -from standalone -to cluster -confirm-all-services-stopped -apply
# 反向切换时将 -from/-to 互换。PostgreSQL使用 -engine postgres；SQLite使用 -engine sqlite，-database填写现有数据库文件的绝对路径。
```

工具严格核对连接的数据库身份、预期旧模式、近期节点心跳、有效租约以及仍在运行的请求、探测、导出和邮件；不满足条件就拒绝切换。尚未登记模式的旧库若已有集群标识，按集群识别；若没有集群标识，则以管理员显式指定的 `-from` 作为旧模式，因此必须先确认旧部署方式并停服。停止后至少等待45秒心跳过期，并等现有请求租约截止。若异常退出留下运行中记录，先以**原模式**启动完成中断恢复并处理未确认投递，再停服重试，不能手工删除证据来绕过检查。模式切换只修改模式记录，保留集群名称、未知用量和金额预留，不迁移表结构、不重放请求。切换成功后只启动目标模式；同库回到集群时仍须沿用原集群名称。镜像回退和配置回滚分别处理，保留升级前数据库备份。

监控服务、回环端口、固定收件人 SMTP、单独邮件发送配置及容量估算口径见 [监控部署](monitoring/README.md)。监控是独立 overlay/profile；指标接口启用后必须有专用令牌文件。探测金额配置需先核实供应商的单次收费上限，关联精确模型及渠道配置；没有有效约定仍不执行受金额预算保护的探测。核销供应商账单不会改变原生用户余额或模型价格。

## 雨云独立测试站（2026-11-19 已部署）

入口为 `https://api.ydyczzpt.tech`；服务器目录 `/opt/newapi-test`。运行命令使用 `compose.yaml` 与 `compose.rainyun-test.yaml`，项目名 `newapi-rainyun-test`，端口 `127.0.0.1:3005`。后者提供独立资源上限及网段 `172.31.251.0/24`，仅适用于已确认没有冲突的此测试环境。实际 `.env` 保存在服务器私有目录，不能提交仓库。

`nginx.rainyun-test.conf` 需要先初始化管理员、通过 webroot 签发同名证书，再启用并执行 `nginx -t`。已部署实例设置 `SESSION_COOKIE_SECURE=true`、`SESSION_COOKIE_TRUSTED_URL=https://api.ydyczzpt.tech`、`TRUSTED_PROXIES=172.31.251.1/32`。证书和自动续期验收见 [构筑记录](../docs/build-v1.5.md)。

验收使用独立模拟上游，路径 `/bad/v1/chat/completions` 固定 503，`/good/v1/chat/completions` 返回固定成功内容与 2/3/5 token。可在已构建网关镜像的机器上执行 `docker build -f deploy/Dockerfile.mock -t newapi-rainyun-mock:lines.3 .`，然后将两个镜像归档、校验并导入服务器。`newapi-mock` 仅随 Compose 的 `verification` profile 启动，不开放主机端口。验收完成后停止该服务。

本机 SSH 隧道将 `127.0.0.1:13005` 转到雨云 `127.0.0.1:3005`。凭据 JSON 在工作区外，包含 `base_url`、`username`、`password`；`base_url` 必须为 `http://127.0.0.1:13005`。脚本携带可信公开 Host/Origin，通过原生校验，不降低服务器来源限制。

```powershell
python scripts/smoke-rainyun.py --credential-file C:\private\rainyun-login.json --result-file C:\private\rainyun-smoke.json --allow-isolated-fixture-write
# 备份并重启专用网关后，只读核对旧请求及配置；不再发起模型调用
python scripts/smoke-rainyun.py --credential-file C:\private\rainyun-login.json --verify-receipt C:\private\rainyun-smoke.json --result-file C:\private\rainyun-restart.json
```

写入验收仅接受空线路、未启用通知且没有真实渠道的独立网关。它保留合成日志和审计记录，结束时停用测试渠道/令牌并恢复配置与价格，不触碰 SMTP。只读重启模式只登录、查询、登出。当前模拟换线、原生单笔结算、重启持久化及真实公网登录均已通过；真实渠道与 SMTP 尚需管理员配置，尚未执行真实供应商/外部邮件测试。
