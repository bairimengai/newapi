# healthkit 质量和健康状态

独立标准库模块。`Assess(QualityRule, Evidence)` 将协议证据区分为 `success`、`failure`、`unknown`、`cancelled`、`caller_error`。无用量不等于零；默认只有可信上游用量参与阈值，本地估算须明确允许。完整工具结果可代替正文，设置 `RequireText` 则要求正文。错误、空回复、Token 不达标同时出现时只产生一个失败结果，同时保留全部原因。

`ObservationIncomplete` 专门表示采集超限、无法识别的协议或不完整工具参数，区别于上游传输未完成；此时不把未观测到正文当作空回。已知且可信的上游错误或 Token 越界仍可判失败。集成层不得把“证据不全”再次伪装成已确认的上游断流。

`New(DefaultRule())` 创建引擎。每个实体使用独立 key（例如 `channel:1`、`model:1:gpt-4.1`）。请求开始时取得 `Snapshot(key).Epoch`，重试结束后聚合该实体最终结果，再 `Observe(key, Sample{RequestID,Epoch,At,Outcome})`，同一请求同一实体不重复计数。模型失败后由同渠道另一模型救回：原模型失败、救回模型成功、渠道成功。调用方负责这样的最终聚合。

`Rule.Comparison` 明确选择 `success_below`（严格小于）或 `failure_at_least`（大于等于）。`MinSamples` 为比例规则门槛；取消、未知、调用方错误排除分母。`MaxSamples` 限制窗口内有效样本，去重记录在窗口结束前保留。`InstantFailure` 是独立的即时规则。动作是 `disable` 或 `deprioritize`，置后不等于禁用。

`Force(key, until, now)` 清除自动处罚并建立新 epoch，强制期内继续统计但不自动处罚；`until` 为零表示直到取消。`Tick(now)` 处理强制到期和窗口过期，到期重新积累样本。`CancelForce` 同样开启新周期。旧 epoch 的迟到结果返回 `ErrStaleEpoch`。`Disable(key,true,now)` 的人工停用不会被 Force 或探测复活，必须 `Enable`。

`Recover(key, Probe)` 支持每轮 D 次、连续或累计 S 次达标；未知不算成功，连续模式未知会断开连续成功。探测与真实流量样本隔离。`CoverageTargets` 声明渠道需要覆盖的所有模型；每次真实探测传对应 `CoverageTarget`，各目标单独累计 D/S，全部达标才恢复。轮次、状态代次、去重和覆盖进度全部可序列化。

`SnapshotAll` / `Restore` 深拷贝完整状态，包含统计窗口、去重、人工状态、强制到期和恢复进度。恢复后应先 `Tick`，将到期事件与状态一起事务保存，再接流量。`Configure` 更改规则会创建新统计周期但保留确认的处罚状态。`SetComplete(false)` 在统计不完整时暂停自动动作。

返回的 `Event` 供事务事件表和邮件 outbox 使用。库只有进程内互斥锁，**不能独立提供多副本的分布式一致性**；集成层须使用单个权威进程，或对所有读取、去重、状态更新和事件写入提供共享事务/租约。所有计费、邮件、HTTP 探测、人工原生渠道状态由调用方处理。

持久化失败后可 `SetComplete(false)` 暂停统计处罚，存储恢复时通过 `RestartEpoch` 丢弃不完整窗口，事务保存新周期和事件后再继续；不能把有缺口的旧样本重新标为完整。

验证：`go test ./...`。测试覆盖阈值精确边界、最小样本、去重、窗口/上限、质量证据、人工停用保护、强制期、旧 epoch、D/S、全目标覆盖和持久化恢复。
