const engineeringCases={
control:{title:'Go管理服务离线',status:'已生效调度继续',request:'使用最后有效配置；网关仍执行有限重试和具有完整数据的健康判断，不同步等待管理服务。',recovery:'暂停新发布、外部检测计划与邮件；恢复后按事件游标补齐，重复命令去重。共享健康存储故障须另行处理。',proof:'验收E07：停管理服务再恢复，不能重复执行旧强制命令，也不能假称配置已发布。'},
billing:{title:'原生账务MySQL不可用',status:'拒绝新收费调用',request:'无法可靠鉴权、预扣或结算时，不通过“先调用、以后补扣”掩盖故障。在途请求按实际阶段记录待核对状态。',recovery:'恢复原生账务依赖并幂等核对；上游已执行时，不能重新请求模型来补账。',proof:'验收E05/E08：分别在预扣前后及结算前后断库，核对余额、退款与未知状态。'},
logs:{title:'仅诊断日志库不可用',status:'有界缓冲与降级',request:'原生业务库正常时可在有限缓冲范围内继续；诊断缺口可见，不能无限占内存。关键持久化无法承接时限流。',recovery:'重放按事件ID去重；比例健康统计不完整时暂停新比例处罚，保留最后已确认状态。',proof:'验收E09：断日志库并压流，队列有上限；账务不能走丢弃诊断的策略。'},
smtp:{title:'SMTP拒绝或超时',status:'推理继续',request:'邮件发送不阻塞推理，也不撤销已执行的停用或切换。',recovery:'通知入持久队列、退避重试、最终失败可查；SMTP接受不等于已读，结果不确定时同事故ID帮助识别重复。',proof:'验收E10：模拟拒绝、接受后断连，检查路由响应与通知状态。'},
coordination:{title:'多实例协调不可用',status:'停止受影响准入',request:'严格全局轮询模式下不悄悄回退各节点独立游标；没有已验证备用协调器时，拒绝相关新增调度。',recovery:'恢复共享状态和代次后再放行；原生账务、停用状态与任务租约分别核验。',proof:'验收E15：共享依赖分区时，无双重样本、双主恢复或伪称全局顺序。'},
stream:{title:'输出后才发现质量失败',status:'停止新增回答',request:'保留当前响应的真实结果，不撤回已输出内容，不拼接另一个模型回答；心跳也属于已写出响应。',recovery:'记录质量原因和用量来源，更新后续请求的候选资格；邮件注明本次未换线救回。',proof:'验收E04/A45：模拟心跳、正文或工具事件后故障，实际不能再发替代回答。'},
restore:{title:'从备份恢复服务',status:'先校验再恢复任务',request:'隔离恢复环境，核对账号、账务、Key解密、版本及健康状态；不能同时开启两套环境双写。',recovery:'先暂停探测和邮件，核对事故与待发记录，再恢复任务；游标重建建立新代次。',proof:'验收E13：在隔离环境实测RPO/RTO，不能仅凭备份任务成功宣称可恢复。'},
cold:{title:'冷启动没有可信配置',status:'就绪检查失败',request:'显式绑定线路不能拿空配置绕回原生或未配置渠道。配置及硬约束无法验证时拒绝相关增强调用。',recovery:'加载完整已确认快照及当前状态后才就绪；后台显示失败原因和版本。',proof:'验收E12：删除或损坏测试快照并阻断加载，不能伪报服务已就绪。'}
};
function engineeringFault(){const item=engineeringCases[$('engineering-fault').value];$('engineering-title').textContent=item.title;$('engineering-status').textContent=item.status;$('engineering-request').textContent=item.request;$('engineering-recovery').textContent=item.recovery;$('engineering-proof').textContent=item.proof;}
$('engineering-fault').addEventListener('change',engineeringFault);engineeringFault();
