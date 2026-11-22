# routekit 调度内核

纯 Go 标准库、独立模块，负责一次用户请求的有界候选选择。没有 HTTP 转发、渠道凭据、MySQL 或计费依赖，可嵌入 New API 原生 relay。

## 接入契约

1. 原生认证、用户和令牌模型权限、分组检查完成后调用 `Begin(Request{Authorized: true, ...}, eligibility)`。`TokenID` 使用十进制字符串，`Group` 是原生已解析的有效分组。`ErrUnmanaged` 才表示没有绑定增强线路；显式绑定但失效或缺少别名必须返回错误。
2. `Next(ctx)` 返回一个 `Target`，同时消耗一次 C/H/L/T 额度。每个 permit 最多发起一次真实上游调用，包括渠道内多 Key 切换；真正重发前必须再次取得 permit。
3. 调用 `Record(Result{Attempt: target.Attempt, ...})` 关闭本次尝试。`Retryable` 由原生适配器分类决定；`NextModel` 跳过当前模型剩余重试，`NextChannel` 跳过该渠道当前线路内剩余模型。不填跳过标志则先重试当前模型。
4. HTTP/SSE 输出一旦开始，立即 `MarkResponseWritten()`，或在 `Record` 中传 `ResponseWritten: true`；之后不能重试或换线。成功、不可重试错误、取消、超时、耗尽均终止会话。
5. 原生传输应使用 `Metadata().Deadline` 与调用方 deadline 中较早者；内核不执行网络或等待。`Next` 不会等待并发中的尝试，直接返回 `ErrInFlight`。

```go
r, err := routekit.New(config)
if err != nil { return err }
s, err := r.Begin(routekit.Request{
    TokenID: "123", Group: "default", Alias: "a", Authorized: true,
}, func(t routekit.Target) bool {
    return channelStillAllowed(t.ChannelID, t.Model)
})
if err != nil { return err }
for {
    target, err := s.Next(ctx)
    if err != nil { return err }
    result := relayExactlyOnce(target) // 使用现有协议适配、用量及计费链路
    if err := s.Record(result); err != nil { return err }
    if result.Success { return nil }
}
```

`Eligibility` 在选候选及每次发送前重新调用，适合查询实时渠道停用、模型健康、Key 和有效分组限制；回调应快速且不得调用同一 Session。可以用 `SetEligibility` 替换回调。模型价格不由本包修改。

`SetDeprioritized` 接受同类型回调：渠道检查时 `Target.Model` 为空，模型检查时带真实名。同优先级健康渠道先选，置后渠道保留为后续候选；同渠道内置后模型排到健康模型之后，不会被当作禁用删除。

## 配置与调度

- `Bindings` 的覆盖顺序为 `Tokens > Groups > Global`。空值表示继承，不扩展原生权限。
- 一个 `Line` 包含多个 `Pool`；一个 Pool 对应一个公开 `Alias`，渠道各自配置真实 `Models`。所有启用开关需明确为 `true`。
- `Mode: "model_priority"` 按当前线路、当前别名下所有模型的 `position` 跨渠道选取。1 为首选，未设置或为 0 的模型排在末尾，同顺位按配置顺序排列。例如可依次调用 A/a、B/d、A/b、B/c。禁用的渠道和模型会被跳过，健康降权候选排在健康候选之后。每个模型仍遵循当前请求的重试预算。
- 渠道调度模式下，渠道 `Priority` 数字越大越先尝试。同优先级 `Mode: "sequential"` 顺序轮换；`"weighted"` 使用平滑权重轮换。权重不是一次请求内重复发送次数。权重为零的渠道在 weighted 模式不参加，在 sequential 模式仍参加。
- `ModelMode: "rotate"` 独立轮换渠道内首选模型；`"priority"` 每次从所配置顺序开始。先选渠道再选模型，因此三模型渠道不会平白获得三倍流量。
- 当前候选重试耗尽后，模型列表模式继续尝试下一个可用顺位。渠道调度模式先走渠道内剩余模型，再走剩余同级渠道、低优先级渠道。两种方式最后都按显式 `Fallbacks` 深度优先顺序遍历。
- 全局游标只影响每条线路的新请求首选渠道；请求内失败遍历不推进渠道全局游标。模型游标在首次选中该渠道时推进一次，重复请求同一模型不推进。
- 默认 `Candidate=2, Channel=3, Line=4, Total=6, TimeoutMS=120000`，均包含首次发送。配置零使用默认值。C/H/T 从入口线路确定，跨线路累计；备用线路可用自己的正数 `Line` 覆盖 L，否则继承入口 L。同渠道/模型身份不含线路 ID，避免换线重置。

`Publish` 验证循环引用、无效模式、负数预算/权重、重复成员和全零权重层级，并深拷贝后原子发布。线路相同 ID/Version 内容不可变化；修改需升版本，回滚可发布曾经使用的相同内容版本。在途 Session 保留原快照，实时健康状态通过回调生效。

`Metadata` 返回绑定来源、入口版本及 deadline；`LastTarget` 返回最后一次尝试的选择和计数；`Counts` 返回总次数、失败次数、候选/渠道/线路累计值；`Snapshot` 返回隔离副本。健康统计应在整个请求不再可能重访实体后按 request_id 去重，本包的失败次数是实际尝试数。

## 范围与验证

游标当前在进程内共享，并发安全；多副本之间需要外置 Redis/事务协调才能宣称全局轮询。模块不保存健康历史、变更审计、邮件或日志，也不负责账单。未知网络结果已消耗的发送次数不能回退。

```powershell
go test ./...
go test -race ./... # 需要支持 race 的 C 编译器环境
```

测试覆盖两层轮询、70/30 分配、累计预算、同候选跨线路、实时停用、显式跳转、快照、取消、流式输出界限和并发调度。
