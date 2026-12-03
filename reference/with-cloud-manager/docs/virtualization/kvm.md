# 自有 KVM 站点和虚拟机管理

[返回云管文档目录](../../README.md)

## 自有 KVM 控制台

项目操作者和管理员可从虚拟机清单进入“创建 KVM 虚拟机”。选择宿主机、网络、容量与启动来源，预留后核对到期时间和站点分配的地址，再提交独立审批。未提交的预留可释放。浏览器在同一标签页按租户、项目及身份保留当前申请，刷新后可重试原预留或找回已提交的 VM。

从控制台左侧打开“KVM 运维”。虚拟机列表显示站点、当前宿主机、状态和已分配的 IPv4。宿主机列表显示故障域、隔离或排空状态及最近一次容量上报时间。两个列表都可用站点 ID 筛选，点击资源 ID 可以查看详细配置和最近观测。

项目操作者和管理员可为运行中的虚拟机申请优雅关机或重启，也可为已关机的虚拟机申请开机。管理员可为已关机的虚拟机申请退役。审批角色可处理待审批的创建、关机、开机、重启和退役申请，也可在宿主机代理领取前拒绝已排队的步骤。提交使用当前虚拟机版本和控制台会话的 CSRF 凭据。遇到版本变化时，在详情中刷新并重新确认。执行结果随宿主机代理的观测更新。

在虚拟机详情打开“实时迁移”可查看按申请时间排序的历史与各阶段回执。管理员可从同站点候选宿主机中选择目标，独立审批人可批准，或在派发前拒绝。派发后需要终止时，回执会核对两端宿主机的最新隔离状态和代次，再由审批人提交现场证据摘要。详见下文的实时迁移前提和现场证据要求。

虚拟机详情的“冷迁移与单机疏散”按源状态提供申请入口。项目成员可分页查历史和目标预留。管理员核对备份与现场证据后提交，独立审批人可批准或拒绝。回到虚拟机详情可核对新的宿主机和目标任务状态。

在宿主机详情打开“宿主机隔离与重新接入”可查看隔离事件和分代次的阻塞清单。管理员可以停止或恢复新放置、申请隔离及重新接入。独立审批人可确认带外隔离、登记疏散源端清理证据，以及批准或拒绝重新接入。清单可打开相关虚拟机、现场恢复记录或实时迁移回执。

在隔离工作台打开“宿主机疏散”可分页查看批次、预案和逐台迁移回执。宿主机正常或隔离待确认时，管理员可登记预案。确认隔离后可提交手工批次。按候选清单为同一宿主机选取 1 至 16 台 VM，逐项核对站点备份镜像和证据摘要，再确认提交。浏览器在同一标签页按项目、宿主机和身份保存提交快照，刷新后可按原 ID、版本和成员顺序重试。项目成员可追踪预案及其生成的批次，管理员可撤销仍处于已登记状态的预案，独立审批人可从批次打开逐台迁移回执审批。

虚拟机详情中的“保留卷与清理历史”按原放置显示退役卷、迁移源卷及清理回执。宿主机详情和隔离工作台可进入进行中的保留卷清理列表。

### 宿主机计划维护

执行 `cloud-manager migrate`，确认 `0305_kvm_host_maintenance_windows` 完成后升级 API。管理员排空宿主机以停止新放置，通过实时迁移、冷迁移或退役流程处理留在该宿主机的虚拟机。排空后保持 `observe-host` 采样运行。在宿主机详情查看「维护就绪检查」。项目成员也可调用 `GET /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/hosts/{host}/maintenance-readiness`。

```bash
cloud-manager kvm get-host-maintenance TENANT PROJECT SITE HOST
```

报告只在宿主机已排空、无隔离状态、当前版本有 90 秒内的 libvirt 空清单证据，且控制面无未结任务时返回 `ready: true`。未结项分别统计仍分配的虚拟机、有效放置预留、实时和冷迁移、待确认的疏散源端清理与保留卷清理。代理换绑、撤权、重新排空或新报告缺失有效空清单会使旧证据失效。报告以 `checked_at` 为准。有活动窗口时，一并返回 `active_maintenance_id`。

1. 管理员在宿主机详情点击「开始计划维护」，或向同一宿主机下的 `POST /maintenance-windows` 提交 `{"id":"planned-001"}` 和当前版本的 `If-Match`。收到回执并复核现场后再开展维护。活动窗口复用排空状态阻止新放置，并暂停受理新的保留卷清理。数据库也阻止活动窗口期间的恢复调度。
2. 现场维护结束后，保持宿主机排空并运行采样，直到当前版本的新空清单通过检查。管理员点击「完成计划维护」，或调用 `POST /maintenance-windows/{id}/finish` 并提交当前版本的 `If-Match`。窗口持续有效直到显式完成，代理换绑及隔离后的重新接入仍按原有流程审批和核验。
3. 管理员确认完成回执后，可另行恢复调度。宿主机需重新上报容量才可接收新的放置。项目成员可通过 `GET /maintenance-windows/{id}` 核对原始操作者、宿主机版本、代次与空清单时间。响应丢失时，用原操作者、窗口 ID 和请求版本重试同一操作。

```bash
cloud-manager kvm start-host-maintenance TENANT PROJECT SITE HOST HOST_REVISION < maintenance.json
cloud-manager kvm get-host-maintenance-window TENANT PROJECT SITE HOST MAINTENANCE_ID
cloud-manager kvm finish-host-maintenance TENANT PROJECT SITE HOST MAINTENANCE_ID HOST_REVISION
```

#### 需要重启的维护窗口

执行迁移 `0307_kvm_maintenance_reboot_evidence` 并升级 API。在目标 Linux 宿主机上给现有采样命令启用 `--boot-evidence`。代理在本地 libvirt 采集确认宿主机 UUID 和空清单后，读取内核启动标识。上报仅携带由宿主机 UUID 和启动标识计算的 SHA-256，绑定当前宿主机管理版本与采样序号。

```bash
cloud-manager kvm observe-host TENANT PROJECT SITE HOST GENERATION --boot-evidence < limits.json
```

当维护就绪查询同时返回 `ready: true` 与 `boot_observed: true` 时，可在开始维护的确认界面选择「要求宿主机重启后才能完成维护」。也可给 `start-host-maintenance` 提交 `{"id":"planned-reboot","require_reboot":true}`。开始后至少再采样一次。查询返回 `reboot_armed: true` 表示窗口内的启动基线已写入回执，此时可执行现场重启。完成依据是同一宿主机在窗口内基线之后、当前版本及序号下采集的空清单，启动摘要须区别于开始和基线两次记录的摘要。若第一次窗口内采样时宿主机已重启，系统会以该次采样为基线，继续等待之后的重启。查询返回 `reboot_observed: true` 后，管理员可按原流程完成维护并恢复调度。

回执保留开始、窗口内基线与完成时的启动摘要，供站点验收核对。升级期间的旧版采样仍可提供空清单。若新版证据被更晚的旧版上报覆盖，窗口继续等待新的有效观测。现有普通维护可继续按原流程完成。

API 提供 `GET /v1/tenants/{tenant}/projects/{project}/kvm/hosts` 和 `GET /v1/tenants/{tenant}/projects/{project}/kvm/vms`。两者需要项目查看权限，按站点和资源 ID 排序，默认 50 条且最多 100 条。可传 `site` 限定站点。存在后续记录时，将响应 `data.next` 原样传给同一列表的 `after`，并保留原站点筛选。虚拟机清单使用稳定的 VM ID，放置迁移后仍显示该 VM 的当前宿主机。

## 自有 KVM 站点与宿主机放置

执行 `cloud-manager migrate`，待 `0111_kvm_placement` 完成后启动 API。宿主机按租户、项目和站点绑定。每台物理机的 libvirt UUID 全局唯一，每个代理服务主体在租户内只绑定一台宿主机。代理在该项目中使用独立的 `viewer` 服务身份，使用短期 Bearer 凭据通过 HTTPS 上报。

```bash
cloud-manager kvm register-host TENANT PROJECT SITE < host.json
cloud-manager kvm get-host TENANT PROJECT SITE HOST
cloud-manager kvm change-host TENANT PROJECT SITE HOST REVISION < change.json
```

```json
{"id":"host-01","uuid":"feaa8a19-4765-4bb4-a383-3a1011ba0001","agent":"host-01-agent","failure_domain":"rack-a","networks":["tenant-net"],"storage_pool":"vm-local"}
```

登记和排空需要项目管理员。变更主体接受 `{"action":"drain"}`、`{"action":"resume"}` 或 `{"action":"rebind","agent":"host-01-next"}`。CLI 将当前管理版本送入 `If-Match`。换绑提升代理代次并进入排空，恢复后须有新上报才能再次放置。换绑后撤销旧服务身份或令牌。已撤销项目成员权限的代理立即失去上报和放置资格。

在受控的 Linux KVM 宿主机上使用 `observe-host`。为运行账号授予 libvirt 只读权限，并配置 `CLOUD_MANAGER_API_URL` 与代理自己的 `CLOUD_MANAGER_API_TOKEN`。预先核对宿主机 UUID、活动 libvirt 网络名称、专用本地存储目录和分配上限。代理仅读取本地 `qemu:///system`，以 NUMA 内存、在线逻辑 CPU 及目录卷的实时可用空间限制上报值。目录池支持 ext 系列、XFS 和 Btrfs。磁盘池须归宿主机独占，系统与其他项目的预留由运维留在配置上限之外。[virsh](https://www.libvirt.org/manpages/virsh.html) · [libvirt 能力 XML](https://libvirt.org/formatcaps.html)

非空宿主机通过 `POST /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/hosts/{host}/vm-inventory` 一次核对最多 256 个域 UUID。只有当前宿主机绑定的服务身份可查到本站、同项目且仍有持久预留的域。代理最多并行核验四个域，核对持久配置和运行中配置中的归属、vCPU、内存、启动卷及网络。域清单前后必须一致。发现未知域、配置漂移、对账失败或所需网络未激活时，本轮上报零可放置容量。采样开始时无法验证宿主机身份或无法提交报告时，平台依照最近一次报告的有效期判定。站点应维持对 libvirt 和卷池的独占管理。

域全部核验通过后，仍可使用宿主机剩余容量。平台在宿主机锁下扣除所有代次的未释放有效预留，已绑定虚拟机也继续占用。磁盘以配置上限和文件系统实时可用量中较小者作为预算，再扣除预留，避免在稀疏卷或共享区块上提前计入空间。

```bash
cloud-manager kvm observe-host TENANT PROJECT SITE HOST 1 < limits.json
```

```json
{"vcpu":24,"memory_mib":65536,"disk_mib":512000}
```

先升级 API 副本，再更新内置站点代理。按 30 秒采样并串行运行同一宿主机的采样进程。90 秒内没有新报告会失去放置资格。重复提交同代次、同序号、同容量且证据有效的报告返回原观测时间。内置采样器会上报 `inventory.host_revision` 和 `inventory.domains`，平台在宿主机锁下复核版本及已核验域是否仍有有效记录。代次、序号、版本或域证据过期返回 412。受信外部站点代理可以通过 `report-capacity HOST < report.json` 提交 `uuid`、`generation`、`sequence` 和 `capacity`，也可附带 `inventory`。内置采样器提供 CPU、内存和本地磁盘。使用 GPU 放置需登记 `gpu_model`，并由受信外部代理上报 GPU 数量。

```bash
cloud-manager kvm reserve TENANT PROJECT SITE request-042 < placement.json
cloud-manager kvm get TENANT PROJECT SITE PLACEMENT
cloud-manager kvm release TENANT PROJECT SITE PLACEMENT
```

```json
{"vcpu":2,"memory_mib":4096,"disk_mib":20480,"network":"tenant-net","storage_pool":"vm-local","excluded_failure_domain":"rack-b","ttl_seconds":300}
```

放置需要项目执行权限，匹配网络、存储池、剩余容量，以及可选的 `required_host`、`failure_domain`、`excluded_failure_domain` 和 GPU 型号。预留有效期为 1–900 秒，无合适容量返回 409。同一请求人、项目、站点用相同幂等键和输入重试时返回原记录，包括过期或已释放的状态。原请求人和项目管理员可以主动释放。登记、主机管理变更、预留和释放与 `cmp_kvm_events` 在同一事务提交。严格 OpenAPI 见 `/openapi.json` 下的 `/kvm/sites/` 路径。

#### 放置组

应用迁移 `0299_kvm_placement_groups`，升级所有处理 KVM 请求与疏散计划的 API 和控制器后，再使用可选的 `placement_group` 字段。组 ID 在租户、项目和站点内有效，首次成功预留固定组策略。已有组的请求必须使用相同策略。

```json
{"vcpu":2,"memory_mib":4096,"disk_mib":20480,"network":"tenant-net","storage_pool":"vm-local","ttl_seconds":300,"placement_group":{"id":"frontend","policy":"anti-affinity"}}
```

- `affinity` 将组成员放在同一宿主机。该宿主机容量不足、正在排空或失联时，后续申请返回 409。
- `anti-affinity` 将组成员放在不同故障域。同一个机架内的两台宿主机只可承载该组的一个成员。

预留中的成员和已绑定的 VM 都参与约束。预留到期并被回收或释放后，位置可供其他组成员使用。API 和 CLI 可省略 `required_host`，让控制面选择满足条件的宿主机。控制台创建表单允许指定组和策略，并校验手选宿主机的预留结果。VM 详情展示组关系。

实时迁移候选列表按组策略筛选目的宿主机，审批时在事务内重新核对。该次迁移未收敛前，源端和目的端都计入其他组成员的放置约束。实时迁移、冷迁移和故障疏散保留 VM 的组关系。普通冷迁移目标预留须显式使用同一放置组，故障疏散的目标自动继承。控制面按单台 VM 执行迁移。若同宿主机亲和组仍有其他成员，申请迁往另一宿主机会因约束冲突而被拒绝。若需回退到旧版控制面，先暂停 KVM 放置与迁移，排空已经批准的迁移，并保留放置组迁移及数据。

### 宿主机故障隔离与重新接入

应用迁移 `0123_kvm_host_fence`，升级处理 KVM 请求的 API 副本及宿主机代理。宿主机疑似失联或已有命令结果未知时，管理员向宿主机路径下的 `/fence` 提交 `action=request` 和物理宿主机 UUID。所有隔离变更需要当前宿主机版本 `If-Match`。申请会进入 `pending`，推进代理代次、清空容量样本并阻止放置、代理上报、DHCP 配置和 VM 派发。现有预留和未决 VM 状态继续保留。

站点人员通过带外手段隔离原宿主机，保存可核验的证据原件。已经发到宿主机的命令仍可能完成。独立审批人核对物理身份和现场证据后提交 `action=confirm`、`uuid` 与 `evidence_sha256`，将状态推进为 `fenced`，供后续故障处置核对。

项目成员可从 `GET /fence` 查询当前宿主机状态和隔离历史。事件按宿主机版本降序排列，`limit` 默认为 20，范围为 1–100。将上一页的 `next` 作为 `after` 继续读取，直到响应不再返回 `next`。历史上界由首页的 `snapshot_revision` 固定，后续页的 `host` 仍反映当前状态。其他宿主机的游标返回 412，每一页都重新校验项目访问权限。控制台的“隔离历史”支持上一页和下一页，刷新工作台可读取最新事件。启用翻页前先升级全部 KVM API 副本。

项目成员可用 `GET /fence/work` 查看阻塞重新接入的虚拟机。清单包含宿主机 UUID、版本和隔离代次，以及各任务的 ID、版本、状态和适用的待审批恢复 ID。按虚拟机 ID 分页，`limit` 默认 50 条、最多 100 条。用 `next` 续读同一宿主机的当前代次，游标所属宿主机或代次不符时返回 412。分页读取实时状态，任务处理完毕后从首页复查。对仍在 `awaiting_approval` 或 `queued` 的创建任务，独立审批人可沿用原虚拟机审批入口拒绝并释放预留。

对已有写入可能的任务，执行迁移 `0124_kvm_fenced_vm_recovery`。宿主机处于 `fenced` 时，项目管理员向站点内的 `/vms/{vm}/fence-recovery` 提交 `recovery_id`、`host_uuid`、`fence_generation`、`observed`、`evidence_sha256`，并通过强 `If-Match` 固定该任务版本。现场确认域缺失时还需提供另一份独立证据的 `second_evidence_sha256`。独立审批人用同一版本向 `/fence-recovery/review` 提交恢复 ID 和 `approve` 或 `reject`。成员可用 GET 查看最新申请与审批结果。同一申请人用原版本、原 ID 和相同正文重试时，返回原记录。

| 任务阶段 | 可接受的现场观测与审批结果 |
| --- | --- |
| `staging`、`staged` | `absent` → `rejected` |
| `defining`、`defined` | `defined` → `stopped`，`absent` → `rejected` |
| `starting` | `running` → `running`，`defined` → `stopped`，`absent` → `rejected` |
| `stopping` | `defined` → `stopped`，`running` → `running` |
| `powering_on` | `defined` → `stopped`，`running` → `running` |
| `undefining` | `defined` → `stopped`，`absent` → `retired` |

恢复审批记录现场观测及对应结果。确认缺失进入 `rejected` 或 `retired` 时，事务归还容量和 IPv4 地址预留，继续保留启动卷占用。仍有持久域时保留原预留。若已进入 `rejoin_pending`，需先拒绝该次重新接入申请，回到 `fenced` 再批准虚拟机恢复。

在阻塞项旁打开“查看恢复与现场证据”。控制台依据当前任务阶段列出可接受的观测，确认缺失时要求填写两份不同的证据摘要。同一表单以相同观测和摘要重试时沿用原恢复 ID。独立审批人可核对摘要和申请版本后审批，随后返回宿主机清单确认阻塞项是否移除。

宿主机准备重新接入时，管理员提交 `action=request-rejoin`、`uuid`、`replacement_agent` 与新的 `evidence_sha256`。独立审批人以 `approve-rejoin` 或 `reject-rejoin` 审批该版本。仍有未收敛的创建、写入或观测任务时，平台保留隔离。批准后绑定新的代理服务主体并推进代次，宿主机保持排空。管理员执行原来的 `resume` 并完成新容量上报后，宿主机才能接收新放置。

控制台核对隔离记录和阻塞清单的宿主机 UUID、版本和代次。虚拟机阻塞项、未结束的实时迁移及已派发的保留卷清理仍在时，批准重新接入的入口不可用。处理阻塞项后，在工作台刷新并从首页重新核对。批准后的“恢复新放置”需要管理员另行确认。

```bash
cloud-manager kvm change-host-fence TENANT PROJECT SITE HOST REVISION < fence.json
cloud-manager kvm get-host-fence TENANT PROJECT SITE HOST
cloud-manager kvm get-host-fence TENANT PROJECT SITE HOST NEXT_CURSOR
cloud-manager kvm list-host-fence-work TENANT PROJECT SITE HOST
cloud-manager kvm get-vm-recovery TENANT PROJECT SITE VM
cloud-manager kvm request-vm-recovery TENANT PROJECT SITE VM REVISION < recovery.json
cloud-manager kvm review-vm-recovery TENANT PROJECT SITE VM REVISION < review.json
```

站点验收可归档隔离原始记录和重新接入检查记录，并使用项目只读凭据校验它们与同一隔离代次的确认及独立批准记录。命令按宿主机 UUID 和事件版本定位历史并重新计算文件摘要。见 [KVM 隔离和重新接入证据核验](../acceptance/virtualization.md#kvm-隔离和重新接入证据核验)。

发布验收可进一步签署带外电源、网络隔离、重新接入检查及代理换代证据，并回读当前宿主机绑定与容量上报。见 [KVM 宿主机隔离签名验收](../acceptance/virtualization.md#kvm-宿主机隔离签名验收)。

## 自有 KVM NFSv4 共享存储

执行 `cloud-manager migrate` 应用 `0131_kvm_shared_storage`。站点先准备项目专用的 NFSv4 导出、访问控制及实际容量上限。该导出用于平台管理卷，镜像缓存另外配置。管理员登记不可变的共享池 ID、规范 IPv4、导出路径和 MiB 预算。同一服务地址上的相同导出或包含关系会被拒绝。站点需为每个登记的导出提供独立容量预算，避免用别名重复登记同一后端。

```json
{"id":"shared-data","server":"10.24.0.9","export":"/kvm/compute","capacity_mib":524288}
```

```bash
cloud-manager kvm register-shared-storage TENANT PROJECT SITE < storage.json
cloud-manager kvm get-shared-storage TENANT PROJECT SITE POOL
```

每台候选宿主机先建立可写的持久 libvirt `netfs` 池。配置 `format type='nfs'`、NFSv4/TCP 和服务端锁，源地址和导出与登记一致。在宿主机登记里填写本机 libvirt 池名 `storage_pool` 及 `shared_storage_pool_id`。候选主机可使用不同的本机池名和挂载目录。`observe-host` 校验共享池登记、libvirt 当前与持久配置、Linux 挂载身份和实际文件系统。两份池配置须指向同一批准导出及同一本机路径。绑定的代理还会在启动卷暂存和后续任务执行前检查挂载。 [libvirt 存储池 XML](https://libvirt.org/formatstorage.html) [Linux NFS 锁语义](https://man7.org/linux/man-pages/man2/flock.2.html)

共享池登记不可读或采样失败时，代理尝试上报零容量，并将错误返回给运维调用方。如果并发的正值上报占用了同一序号，代理仅在宿主机绑定、版本和代次相同且序号尚未继续推进时重试一次。恢复后的正值上报须重新通过全部检查。若代理因系统调用阻塞或控制面不可达而无法上报，调度只使用 90 秒内的容量记录。演练时应分别核对错误上报撤容、心跳过期及重新准入三种情况。

站点可将双宿主机的锁交接、同步写入后的数据读回、撤容和探针放置回执一起归档签名，再用只读命令核验。见 [NFSv4 共享存储恢复签名验收](../acceptance/virtualization.md#nfsv4-共享存储恢复签名验收)。

在预留中填写 `shared_storage_pool_id`。省略 `storage_pool` 时允许选择该共享池任意合格的宿主机。CPU、内存及 GPU 按宿主机计费，磁盘预留由候选宿主机共用同一预算。未绑定的放置在成功回收后释放预算，退役后保留的卷继续计为 `retained_mib`。查询回执包含仍在记账的 `reserved_mib` 和 `retained_mib`，代理用 `usage=false` 读取身份与预算。共享池上的新 VM 使用登记镜像及平台生成的独占卷名。冷迁移可显式指定共享池上的目标预留，并在审批时复核目标容量。

## 自有 KVM 网络与 IPv4 地址池

执行 `cloud-manager migrate` 应用 `0115_kvm_ipam`，更新 API 副本和站点代理。管理员在 `POST /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/networks` 登记项目站点网络。在宿主机登记的 `networks` 中使用相同网络名。地址池不可变，规范 IPv4 子网为 /16 至 /30，连续地址段包含 1 至 4096 个可用地址，排除网关、网络地址和广播地址。同一项目站点的地址池子网不得重叠。启用前现有网络的有效预留和已绑定虚拟机须先结算。

```json
{"network":"app","subnet":"10.77.0.0/29","gateway":"10.77.0.1","first_ip":"10.77.0.2","last_ip":"10.77.0.4"}
```

```bash
cloud-manager kvm register-network TENANT PROJECT SITE < ipv4-pool.json
cloud-manager kvm get-network TENANT PROJECT SITE app
```

在已登记网络放置时，IPv4 和宿主机资源在同一事务中预留。默认取最低可用 IPv4，也可在原放置请求中指定 `ipv4`。已占用、越界或地址池耗尽返回 409。收据与 VM 记录包含 `ipv4` 和 `mac`，同键重放返回原地址和状态。未绑定的预留到期或主动释放后可跨宿主机重分配。已绑定地址在关机时保留，在退役确认时随放置预留一起释放。无地址池的网络继续支持原放置流程。

站点管理员在每个候选宿主机预建同名、已激活的持久 libvirt 网络，配置地址池的网关与 IPv4 子网，并从动态 DHCP 范围中排除整段池地址。MAC 由前缀 `02:00` 和 IPv4 的四个十六进制字节组成。例如 `10.77.0.2` 对应 `02:00:0a:4d:00:02`。现场网络须按项目及站点隔离，避免同一二层域的外部地址分配重叠。

```xml
<network>
  <name>app</name>
  <ip address="10.77.0.1" prefix="29">
    <dhcp>
      <host mac="02:00:0a:4d:00:02" name="app-2" ip="10.77.0.2"/>
      <host mac="02:00:0a:4d:00:03" name="app-3" ip="10.77.0.3"/>
      <host mac="02:00:0a:4d:00:04" name="app-4" ip="10.77.0.4"/>
    </dhcp>
  </ip>
</network>
```

### 宿主机静态 DHCP 预览与配置

升级 API 副本后，在绑定的 Linux 宿主机使用当前代理的短期服务凭据，并明确传入站点核实过的本地网络 UUID。预览查询两个配置视图、动态范围和活动 DHCP 租约。仅绑定该宿主机的服务主体可以从 `POST /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/hosts/{host}/dhcp-plan/{network}` 取得对应地址池，旧代次返回 412。

```bash
cloud-manager kvm plan-network-dhcp TENANT PROJECT SITE HOST GENERATION NETWORK NETWORK_UUID
cloud-manager kvm apply-network-dhcp TENANT PROJECT SITE HOST GENERATION NETWORK NETWORK_UUID
```

应用命令需要本地 libvirt 网络写权限，每次最多补齐 16 个地址。只向缺失的生效或持久视图增加静态映射，保留已匹配的条目及现场其他配置。申请作用域、网络 UUID、网关或子网不符，池地址与动态范围重叠，或者既有条目、租约与预期归属冲突时停止。代理在每次调用 `net-update` 前重新校验绑定和代次。站点须独占管理该 libvirt 网络，确保写入期间仅有受控的配置变更。[libvirt net-update](https://www.libvirt.org/manpages/virsh.html#net-update)

输出的 `remaining` 是仍需补齐的地址数，`next` 列出下一批及其缺失视图，`verified_updates` 按已核实的配置视图计数。回执丢失后通过只读核对确认效果。部分写入或中断时，重新执行会从两个视图读取当前状态，仅补齐剩余条目。对于池中已完全配置的网络，预览和应用都返回 `remaining: 0`。

代理为 VM 网卡写入预留 MAC，在定义、启动和启动后确认时都检查本地 libvirt 生效与持久配置，阻止漂移的地址映射进入运行态。现场还需验证真实 DHCP 发放、访客网络可达性和网络隔离。[libvirt 网络 XML](https://libvirt.org/formatnetwork.html#ip-addresses)

## 自有 KVM 虚拟机创建

执行 `cloud-manager migrate` 应用 `0112_kvm_vms`。从项目里已有的有效预留提交创建。首条创建路径使用专用本地目录池里的已预置 raw 启动卷，以及预留中指定的 libvirt 网络。启动卷须供该实例独占，由站点管理员核对操作系统镜像和数据归属。内置创建代理支持 CPU、内存和本地磁盘。

```bash
cloud-manager kvm submit-vm TENANT PROJECT SITE < vm.json
cloud-manager kvm get-vm TENANT PROJECT SITE VM
cloud-manager kvm review-vm TENANT PROJECT SITE VM REVISION < review.json
```

```json
{"placement_id":"PLACEMENT_ID","boot_volume":"boot-ready"}
```

预留原申请人提交创建。同一预留和启动卷重放返回同一 VM，改用其他卷返回 409。受理把原预留转为 `bound`，原 TTL 到期后仍计入宿主机用量。独立审批人发出 `{"decision":"approve"}` 或 `{"decision":"reject"}`。未登记外部写入的任务可拒绝并释放预留。代理领取写入前，API 复核宿主机代次、排空状态以及申请人和审批人的成员版本。

控制台按当前选择预留 5 分钟容量，支持站点登记的 raw 镜像，以及本地池的专用预置卷。镜像字节数须能装入所填磁盘容量。预留请求结果未知时，控制台沿用原幂等键。提交创建结果未知时，从原预留查询 VM ID，并打开审批回执。同一标签页每个项目和身份保留一个待处理的创建申请。

`GET /v1/tenants/{tenant}/projects/{project}/kvm/provisioning-hosts` 为项目执行者提供分页候选，支持 `site`、`limit` 和 `after`。候选要求可用代理授权、近期上报和未排空的宿主机，实际剩余量在预留时重新核对。站点下的 `GET /images` 支持 `limit` 和 `after`。原预留人可通过站点下的 `GET /placements/{placement}/provisioning` 查询预留及已提交的 VM ID。该查询在拒绝和冷迁移之后也保留原 VM 关联。

在绑定的 Linux 宿主机上，运行账号须具备实际定义和启动本地 libvirt 域的权限。站点管理员在本地配置可用启动卷，并使用本项目代理的短期 Bearer 凭据。读取仍走本地 `qemu:///system` 的只读连接。每次运行至多执行一步，按固定间隔重复运行。

```bash
cloud-manager kvm run-vm TENANT PROJECT SITE HOST GENERATION < agent.json
```

```json
{"boot_volumes":["boot-ready"]}
```

代理从任务生成域定义，核对宿主机 UUID、网络、启动卷大小和独占关系。仅在站点有独占 libvirt 管理权且磁盘由受控流程准备时启用。定义与启动各自先登记一次性授权。断连后轮询只点查同一个 UUID、域归属、vCPU、内存、磁盘和网络。已定义的任务可领取启动授权。缺失或属性不符时继续保留容量和启动卷，禁止换绑正在执行的宿主机代理。操作记录的 `running` 表示已观测到 libvirt 域运行，访客操作系统启动仍由站点验证。[libvirt 域 XML](https://libvirt.org/formatdomain.html) · [virsh](https://www.libvirt.org/manpages/virsh.html)

## 自有 KVM 镜像与启动卷

执行 `cloud-manager migrate` 应用 `0116_kvm_boot_images`，更新 API 副本和代理。项目管理员在 `POST /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/images` 登记不可变 raw 镜像。登记包含镜像 ID、小写 SHA-256 和精确字节数，字节数的上限为 32 GiB。镜像 ID 按项目与站点隔离，重复登记返回 409。

```bash
cloud-manager kvm register-image TENANT PROJECT SITE < image.json
cloud-manager kvm get-image TENANT PROJECT SITE IMAGE
```

```json
{"image_id":"base-linux","image_sha256":"0000000000000000000000000000000000000000000000000000000000000000","image_size_bytes":1073741824}
```

站点管理员维护镜像目录，在目录中以 `SHA256.raw` 存放对应文件。也可在 Linux 或 macOS 上用已具备该项目读权限的凭据，从站点维护的 HTTPS 镜像源拉取。

```bash
cloud-manager kvm mirror-image TENANT PROJECT SITE IMAGE < mirror.json
```

```json
{"mirror_url":"https://images.example.net/kvm","image_root":"/srv/kvm-images"}
```

镜像源按文件名提供 `/kvm/SHA256.raw` 原始字节，使用宿主机信任的 TLS 证书。命令拒绝重定向和内容编码，控制面令牌仅用于读取登记合同。数据流到磁盘，校验长度和摘要后重新查询登记与读权限，再原子发布。相同摘要的有效文件可就地复用，损坏目标保留供运维检查。要启动使用此镜像的 VM，各候选宿主机的 `image_root` 都应能读到该文件。

### 目标宿主机备份回执

应用 `0130_kvm_host_images`。在候选宿主机上，用该宿主机绑定的代理凭据执行 `mirror-host-image`。使用与 `run-vm` 相同的本地 `image_root` 和站点维护的 HTTPS 镜像源。代理先验证本机 libvirt UUID、服务绑定和代次，校验尺寸与 SHA-256，并在文件原子发布后上报回执。已存在的文件会重新校验，成功时刷新回执，无需重新下载。

```bash
cloud-manager kvm mirror-host-image TENANT PROJECT SITE HOST GENERATION IMAGE < mirror.json
cloud-manager kvm get-host-image TENANT PROJECT SITE HOST IMAGE
cloud-manager kvm report-host-image TENANT PROJECT SITE HOST IMAGE < report.json
```

回执有效期为 30 分钟，换绑或隔离代次变化使旧回执失效。项目成员可查询版本、状态和有效期。已绑定的代理可向宿主机的 `/images/{image}` 回报 `missing`，提交当前 `revision`、宿主机 `uuid` 与 `generation`、`image_sha256` 和 `image_size_bytes`。探测到本地镜像损坏时，镜像命令也会尝试撤销之前的校验回执。重放相同上报返回原回执，有效期只有通过新版本校验才能刷新。

### 从镜像创建启动卷

提交 VM 时可以传入 `{"placement_id":"PLACEMENT_ID","image_id":"base-linux"}`，或者使用原来的 `boot_volume`，两者择一。预留磁盘容量须覆盖镜像字节数。系统按预留生成独占启动卷名，`cmp-image-` 前缀用于管理生成的卷。提交回执包含镜像摘要、大小和目标卷，同预留同镜像重试返回原 VM。

需要准备镜像的宿主机在 `run-vm` 的本地配置中设置规范绝对路径 `{"image_root":"/srv/kvm-images"}`。也可同时提供 `boot_volumes`。目录池和镜像目录由站点独占管理，程序校验路径和文件类型。镜像准备在临时文件中写入，经精确长度和 SHA-256 校验、授权复核和持久化后，原子发布目标卷。已有目标仅在内容与镜像完全一致且链接状态可以核验时采用。

独立审批后的镜像任务先进入 `staging`。只有发布目标卷、刷新 libvirt 池且核验卷后才成为 `staged`。刷新回执丢失时，下一轮核对已有目标再刷新。准备阶段只有长度或摘要不符才报告 `mismatch`，锁竞争保留原观测供后续重试。代理在定义和首次启动前复查启动卷内容，虚拟机运行后的写入属于该实例。实际宿主机还需验收 raw 镜像启动、存储目录权限与 QEMU 访问。[libvirt 池刷新](https://libvirt.org/formatstorage.html)

## 自有 KVM 虚拟机优雅关机

执行 `cloud-manager migrate` 应用 `0113_kvm_vm_shutdown`，更新 API 副本和宿主机代理。项目操作者对运行中的 VM 提交关机申请。API 为 `POST /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/vms/{vm}/shutdown`，使用当前 VM 版本作为 `If-Match`，持久受理返回 202 和 VM 地址。相同版本并发提交只有一次受理，旧版本返回 412。请求结果不明确时可读取 VM 当前状态。

```bash
cloud-manager kvm shutdown-vm TENANT PROJECT SITE VM REVISION
cloud-manager kvm review-vm TENANT PROJECT SITE VM REVISION < review.json
cloud-manager kvm get-vm TENANT PROJECT SITE VM
```

独立审批人批准后，已绑定的代理通过现有 `run-vm` 领取任务。代理可在宿主机排空期间执行关机，并可处理同一台宿主机上早期代次创建的域。领取关机授权前，API 复核请求者、审批者和代理的有效身份及代次。审批人可在写入授权登记前拒绝申请，VM 恢复为 `running`。

代理核对宿主机 UUID、持久域、所有权和运行配置。运行中的域需要启用 ACPI，代理仅发送一次 `virsh shutdown VM --mode acpi`。新版代理为在 x86 宿主机上新定义的域启用 ACPI。既有运行域缺少 ACPI 时，申请保留在 `shutdown_queued` 并记录 `mismatch`。管理员可在受控维护窗口核对既有域配置和访客支持。已经匹配且关机的持久域可直接完成观测。[libvirt ACPI 配置](https://libvirt.org/formatdomain.html#hypervisor-features) · [virsh shutdown](https://www.libvirt.org/manpages/virsh.html#shutdown)

代理认领后进入 `stopping`。命令回执丢失或访客异步处理关机时，后续轮询只点查。只有确认同一个持久域处于 `shut off` 才更新为 `stopped` 并同事务登记审计。缺失、不符或仍运行时继续保留占用，待观测的关机也会阻止代理换绑。关机后保留域、启动卷和原容量预留，供后续恢复或回收。

## 自有 KVM 虚拟机开机

应用 `0262_kvm_vm_start`，升级宿主机代理和 API 副本后再提交。对状态为 `stopped` 的虚拟机，项目操作者或管理员可在控制台详情选择「申请开机」，也可向 `POST /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/vms/{vm}/start` 提交。带上当前 VM 版本作为 `If-Match`。受理返回 202 和原虚拟机的 `Location`，旧版本返回 412。回执不明确时，读取当前状态。

```bash
cloud-manager kvm start-vm TENANT PROJECT SITE VM REVISION
cloud-manager kvm review-vm TENANT PROJECT SITE VM REVISION < review.json
cloud-manager kvm get-vm TENANT PROJECT SITE VM
```

独立审批后由原宿主机的当前代理领取。排空期间不派发，恢复接入后先上报有效容量。领取前复核申请及审批授权。代理核对持久域归属、启动卷独占、网络、自动启动及托管保存状态，并按 UUID 执行一次 `virsh start`。保留原虚拟机 ID、容量预留、启动卷、IP 和 MAC。[virsh start](https://www.libvirt.org/manpages/virsh.html#start)

登记写入授权前可驳回申请。登记后状态为 `powering_on`，后续轮询通过只读核对确认同一持久域已运行。域缺失、不符或仍关机时继续保留预留并等待核对，期间禁止代理换绑。需要现场处理时，可经宿主机隔离后独立核对域状态。已确认隔离且源域缺失的虚拟机可走故障疏散。

## 自有 KVM 虚拟机优雅重启

执行 `cloud-manager migrate` 应用 `0310_kvm_vm_restart`，升级 API、宿主机任务代理和容量采样代理后再开放申请。

应用迁移 `0310_kvm_vm_restart`，升级 API 与站点代理。对同一台持久虚拟机依次执行 ACPI 关机和开机，保留宿主机、放置、启动卷和地址。项目操作者或管理员可为运行中、所在宿主机可调度且未迁移的虚拟机申请重启，独立审批人审批一次。

```bash
cloud-manager kvm restart-vm TENANT PROJECT SITE VM VM_REVISION
cloud-manager kvm review-vm TENANT PROJECT SITE VM REQUEST_REVISION < approval.json
cloud-manager kvm list-vm-history TENANT PROJECT SITE VM
```

HTTP 使用 `POST /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/vms/{vm}/restart` 和当前版本的强 `If-Match`。`202` 表示申请已持久化，审批沿用原虚拟机审批端点。站点代理在 `vm-work` 轮询中传 `restart=1` 领取新版任务。普通开关机任务仍由原流程领取。

每步先按当前 VM 版本和宿主机代次独立取得一次写入许可。代理核对本机持久域和 ACPI 后才关机，读到原域已关机后才排队开机。开机前再次核对审批双方权限、站点代次、容量、启动卷及本机持久域。读到持久域运行并核对网络后，才在历史中记录重启完成。命令回执丢失后，后续代理只读观测该步骤。

关机后发现审批失效、宿主机排空或代次变化时，系统保留已确认关机结果。已排队的开机步骤仍会在派发前重审授权，独立审批人可取消未派发的步骤。现场无法核实已派发步骤时，沿用宿主机隔离和独立恢复审批。回退版本前应先处理完重启任务并核对虚拟机历史。

## 虚拟机生命周期历史

应用 `0263_kvm_vm_history` 后升级 API 副本。项目成员可在虚拟机详情选择「生命周期历史」，也可读取 `GET /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/vms/{vm}/history`。返回创建、审批、开关机、退役、隔离恢复、冷迁移交接和实时迁移完成等已提交的状态变更。记录按同一 VM ID 保留，并携带当时的宿主机、放置、操作者、状态、观测和时间。一次性写入记录表示 API 已授权代理派发。运行或关机等终态为代理回报或现场审批后的结果。

```bash
cloud-manager kvm list-vm-history TENANT PROJECT SITE VM
cloud-manager kvm list-vm-history TENANT PROJECT SITE VM AFTER
```

以响应的 `next` 续读时固定起始快照。事件版本 `revision` 和快照版本 `snapshot_revision` 使用十进制字符串，保留完整精度。API 默认每页 20 项，最多 100 项。迁移前及旧副本产生的审计记录保留在原账本中。从副本升级后开始关联精确的虚拟机版本，历史应允许出现版本间隔和空页。

## 自有 KVM 虚拟机退役

执行 `cloud-manager migrate` 应用 `0114_kvm_vm_retirement`，更新 API 副本和宿主机代理。项目管理员可对已确认关机的 VM 提交退役。API 为 `POST /v1/tenants/{tenant}/projects/{project}/kvm/sites/{site}/vms/{vm}/retirement`，使用当前 VM 版本作为 `If-Match`，持久受理返回 202 和 VM 地址。独立审批人批准后，现有 `run-vm` 代理才可领取任务。登记写入授权前可拒绝申请并返回 `stopped`。

```bash
cloud-manager kvm retire-vm TENANT PROJECT SITE VM REVISION
cloud-manager kvm review-vm TENANT PROJECT SITE VM REVISION < review.json
cloud-manager kvm get-vm TENANT PROJECT SITE VM
```

代理在授权前后均核对宿主机、持久域归属和关机状态，检查自动启动、托管保存、快照、检查点、NVRAM、varstore 和 TPM。已有依赖、配置不符或身份无法核验时保留域和预留。授权后最多执行一次 `virsh undefine VM`。调用保留 libvirt 默认依赖保护和存储。站点必须维持对 libvirt 与卷池的独占管理。[libvirt undefine 合同](https://libvirt.org/html/libvirt-libvirt-domain.html#virDomainUndefineFlags)

收到回执或断连后，代理都通过完整域清单继续只读核对。第一轮确认缺失后推进观测版本，第二轮必须基于新版本重新读取。期间若再次看到该域，先前的缺失证据失效。平台在同一事务标记 `retired`、释放原放置预留并登记审计。预留显示 `boot_volume_retained: true`，原启动卷保留且继续禁止绑定任何新 VM。文件系统容量采样仍会计入该卷实际占用。退役请求在写入授权登记前发现域已缺失时保持待核对。

## 自有 KVM 保留卷清理

应用 `0133_kvm_volume_cleanups`，更新 API 和宿主机代理。项目管理员按原 `placement_id` 申请清理退役卷或迁移后的历史卷。历史卷仍属于原宿主机。故障疏散产生的旧卷需先确认源域和网络已清理。进行中的冷迁移申请与保留卷清理互斥。

申请正文包含 `cleanup_id`、`backup_image_id` 和站点保留策略审核的 `evidence_sha256`，通过强 `If-Match` 提交当前宿主机版本。独立审批人使用清理回执的 `revision` 批准或拒绝。源代理从本地 `image_root` 读取已登记备份的 `SHA256.raw`，核对其和原卷的准确字节数与 SHA-256。备份沿用镜像目录的 32 GiB 上限。镜像目录需与启动卷池分离，并由站点在独立故障域保管备份。预置旧卷还需出现在代理配置的 `boot_volumes` 中。

```bash
cloud-manager kvm request-volume-cleanup TENANT PROJECT SITE PLACEMENT HOST_REVISION < cleanup.json
cloud-manager kvm review-volume-cleanup TENANT PROJECT SITE PLACEMENT CLEANUP REVISION < review.json
cloud-manager kvm get-volume-cleanup TENANT PROJECT SITE PLACEMENT CLEANUP
cloud-manager kvm list-volume-cleanups TENANT PROJECT SITE HOST [AFTER]
cloud-manager kvm run-volume-cleanup TENANT PROJECT SITE HOST GENERATION PLACEMENT CLEANUP < agent.json
```

绑定代理核对池 UUID、挂载、文件身份、域及 backing chain 引用后，领取一次逻辑删除授权。站点需保持池路径和挂载受控，共享池仅由受管宿主机使用。代理后续刷新卷清单，分别核对文件、libvirt 目录和域引用。两次独立确认缺失后，移除预算中的保留卷占用并释放卷名。卷重新出现会重置观察记录。删除回执丢失后，使用同一代理命令观察结果。 [libvirt 卷删除](https://www.libvirt.org/manpages/virsh.html#vol-delete)

已派发的任务阻塞重新绑定和隔离后重新接入。可按宿主机分页查看当前任务。物理隔离已确认且旧删除进程已停止时，独立审批人可使用清理版本和现场证据结算。确认卷仍在时提交 `observed=present` 和证据摘要，可保留磁盘后重新申请。确认缺失时提交 `observed=absent` 和两份独立证据摘要，结算保留占用。

控制台在申请前核对同站点登记的备份 ID 和字节数。管理员确认独立备份及保留策略后提交，同一表单重试沿用清理 ID。审批使用清理版本。任务已派发且原宿主机进入新的已确认隔离代次后，独立审批人可从隔离工作台登记现场结算证据。结算完成后，活动清单移除该任务，虚拟机的保留卷历史保留回执。

项目成员可在站点路径下通过 `GET /vms/{vm}/retained-volumes` 发现原放置、原宿主机、备份尺寸要求及清理状态，并通过 `GET /placements/{placement}/volume-cleanups` 查询该放置的清理历史。后者按申请时间倒序排列。两者支持 `limit` 和 `after`，默认 50 条且最多 100 条。有更多记录时，使用同一列表返回的 `data.next` 续读。

```bash
cloud-manager kvm resolve-volume-cleanup TENANT PROJECT SITE PLACEMENT CLEANUP REVISION < evidence.json
```

## 自有 KVM 虚拟机冷迁移

执行 `cloud-manager migrate` 应用 `0125_kvm_cold_migrations`。首条路径适用于同一项目和站点、已确认源域缺失且原启动卷仍在保留的虚拟机，以备份恢复到另一宿主机。源虚拟机可经正常退役进入 `retired`，也可经故障隔离后的独立核对收敛为保留启动卷的 `rejected` 或 `retired`。

源宿主机仍可访问时，站点人员用该宿主机绑定的代理凭据执行 `backup-vm`，并传入当前宿主机代次、VM 版本及新的镜像 ID。代理通过 `/hosts/{host}/vm-work/{vm}/backup-plan` 核对项目、物理宿主机和已保留的启动卷，在本机确认域缺失、卷为独占 raw 文件且没有其他域引用。源卷上限为 32 GiB。代理在复制前后复核授权、卷和域状态，校验两次读取的长度及摘要，再以 `0600` 权限发布 `image_root/SHA256.raw`。同一内容可复用已校验的文件。将 `image_root` 设为独立的受控目录。预置启动卷还需列在 `boot_volumes` 中。

```bash
cloud-manager kvm backup-vm TENANT PROJECT SITE HOST GENERATION VM REVISION IMAGE_ID < agent.json > backup-receipt.json
jq '.image' backup-receipt.json > image.json
cloud-manager kvm register-image TENANT PROJECT SITE < image.json
```

站点人员保存收据原件，核对源 VM、预留和备份时间点，将收据或现场核验记录的 SHA-256 用作迁移证据。站点也可提交已独立核对的外部备份。目标代理从 `image_root` 读取已部署的备份。发起迁移的管理员通过原放置接口在另一宿主机预留等量 CPU、内存及磁盘、相同逻辑网络和原 IPv4。目标主机仍需有效容量与网络配置。源 VM 有 IPv4 时，目标的实际网络要支持原地址和 MAC，代理会核对生效及持久 DHCP 映射。

向站点下的 `/vms/{vm}/cold-migration` 提交 `migration_id`、`target_placement_id`、`image_id` 和关联证据的 `evidence_sha256`。用强 `If-Match` 固定原 VM 版本。独立审批人核对镜像和备份关联证据，再向 `/cold-migration/review` 提交 `migration_id` 与 `decision=approve` 或 `reject`。审批使用原版本。相同申请和审批可以重放。过期的目标预留须经拒绝本次申请后重新申请。项目成员用 GET 查询最新申请。

批准事务绑定目标预留、保留原 VM ID 并推进版本，将虚拟机移交到目标宿主机的 `queued` 状态。源启动卷继续保留，旧宿主机的代理无法领取或上报该 VM。现有 `run-vm` 代理核对备份数据、网络和目标主机，依次准备卷、定义和启动。定义与启动各登记一次写入许可，结果未知时只读核对。迁移审批后，通过普通 VM 查询等到 `running` 并核对访客状态。

在控制台选择同站点、同网络的目标宿主机及已登记备份。页面沿用原 VM 的容量、网络与 IPv4 申请目标预留。未提交的草稿可放弃。同一标签页刷新后，可沿用原预留键、迁移 ID、源版本和备份资料继续提交。拒绝显式预留的迁移后，原申请人可从回执释放仍有效的目标预留。

站点虚拟机路径下的 `GET /cold-migration-eligibility` 返回当前源状态和适用的隔离代次。`GET /cold-migrations` 按申请时间倒序分页，默认 50 条且最多 100 条，使用 `after` 续读。`GET /cold-migrations/{migration}` 按 ID 读取审批、目标与源端清理回执。

```bash
cloud-manager kvm request-cold-migration TENANT PROJECT SITE VM REVISION < migration.json
cloud-manager kvm get-cold-migration TENANT PROJECT SITE VM
cloud-manager kvm get-cold-migration TENANT PROJECT SITE VM MIGRATION_ID
cloud-manager kvm review-cold-migration TENANT PROJECT SITE VM REVISION < review.json
cloud-manager kvm get-vm TENANT PROJECT SITE VM
```

## 自有 KVM 实时迁移

应用 `0132_kvm_live_migrations`，升级 KVM API 和两端宿主机代理。首条路径适用于同站点、同一已验证 NFSv4 池、同名 libvirt 池及同一个外部二层网络上的运行中 VM。两台宿主机的 libvirt 网络须是已激活且持久的外部 Linux 网桥，使用 `forward mode="bridge"`、同一网络 UUID、网桥名和端口隔离策略。省略 `port` 与 `<port isolated="no"/>` 等价。Open vSwitch、直连物理网卡、VLAN 和端口组会被拒绝。升级前先结算已派发且启用了端口隔离的迁移。升级两端代理后，对启用了端口隔离的待派发迁移重新运行目标代理，更新准备证据。地址由站点网络分配。此路径要求单个管理 raw 启动卷、明确的 `cache="none"`、兼容的 CPU、QEMU 及 libvirt 配置。 [libvirt 迁移前提](https://www.libvirt.org/manpages/virsh.html#migrate) · [libvirt 网络端口隔离](https://libvirt.org/formatnetwork.html#isolating-ports-from-one-another)

站点为两端代理及 libvirt 守护进程配置经过认证的 TLS 连接。源代理用 `destinations` 将目标宿主机 ID 映射到其专用 `qemu+tls://主机名/system`。目标代理用 `sources` 配置源宿主机的只读端点，站点须验证该凭据可完整列出源端运行及持久域。源代理在派发前检查目标宿主机 UUID、桥接网络和域缺失状态。源派发及目标接管均核对虚拟机网卡的运行态与持久定义。网卡继承桥接网络的端口隔离策略，显式配置须与网络一致。迁移使用 libvirt TLS 隧道保护虚拟机内存数据。 [libvirt 对等迁移与隧道](https://libvirt.org/migration.html)

两端使用已激活且持久的 libvirt 存储池。当前配置和下次启动配置须指向批准的 NFS 服务端及导出，并使用一致的本机池目录。两端代理各自核对本地 NFS 挂载和真实文件。源代理在登记派发前及调用迁移前，分别通过已验证的 TLS 连接复核目标池、raw 启动卷路径与容量，以及其他域是否引用该卷。登记后才发现漂移时，保留派发回执并禁止重发，按下述隔离与终止程序结算。 [libvirt 存储池和卷 XML](https://libvirt.org/formatstorage.html)

```json
{"destinations":{"host-two":"qemu+tls://host-two.example.net/system"}}
```

```json
{"sources":{"host-one":"qemu+tls://host-one.example.net/system"}}
```

```bash
cloud-manager kvm request-live-migration TENANT PROJECT SITE VM VM_REVISION < migration.json
cloud-manager kvm review-live-migration TENANT PROJECT SITE VM MIGRATION VM_REVISION < review.json
cloud-manager kvm get-live-migration TENANT PROJECT SITE VM MIGRATION
cloud-manager kvm run-live-migration TENANT PROJECT SITE HOST GENERATION VM MIGRATION < migration-agent.json
```

管理员在申请正文提供 `migration_id` 和 `target_host`。独立审批人提交 `{"decision":"approve"}` 后，目标 CPU 和内存进入预留，磁盘继续沿用同一共享卷。先在目标运行代理完成本地检查及源端身份核验，再在源运行代理派发。目标准备证据有效期为 90 秒，可再次采样。源代理登记派发后，完成第二轮探测，紧接着向控制面复核申请人和审批人权限、目标代理和容量、准备证据时效以及已登记的迁移版本。复核未通过时停止 libvirt 调用，保留派发回执和两端占用。随后重跑代理只进行观察。源代理报告原域已消失后，目标代理核对本地运行域及其持久定义的 UUID 和 MAC，经只读 TLS 验证源宿主机 UUID，并再次查询源端全部域。源端失联、身份错配或原域重新出现时，平台保留原归属和目标预留。复核通过后，平台在同一事务切换宿主机归属和计算预留，保留 VM ID、放置 ID、启动卷和原创建请求的幂等记录。

暂停实时迁移代理与派发后，应用 `0222_kvm_live_migration_source_verification`，升级全部 KVM API 副本与两端代理，再启用作业。新派发要求源代理提交 `verify_before_write=true` 并调用 `verify`，旧代理的派发请求会被拒绝。已批准的旧准备回执需要在目标端刷新。已经派发的迁移可使用新代理按原记录继续只读观测。API、CLI 和控制台回执公布已登记的 `prepared_source_uuid` 与 `verified_source_uuid`。旧回执缺少现场复核记录时省略对应字段。

现场验收可用 `cloud-manager operations verify-live-migration` 将已批准的采样阈值、来宾数据和回退原件与指定迁移回执核对。见 [KVM 实时迁移现场测量](../acceptance/virtualization.md#kvm-实时迁移现场测量)。

在虚拟机 API 下，`GET .../vms/{vm}/live-migrations` 为项目成员提供申请记录，包含最近一次准备、派发和交接时间。`GET .../vms/{vm}/live-migration-targets` 为管理员提供同站点候选，按照池、网络、排空和隔离状态、上报新鲜度及报告容量初筛。候选查询不会预留容量。审批时根据实际占用重新计算，宿主机代理在执行时核验 TLS 与本地桥接。两个列表都支持 `limit` 和 `after`，默认 50 条且最多 100 条；有更多记录时返回 `data.next`。控制台在同一次确认的重试中沿用原申请 ID 与 VM 版本。

派发前，独立审批人可拒绝迁移并释放目标计算预留。派发后发生无法收敛的故障时，先按宿主机隔离协议分别确认两端的新隔离代次。现场证据须证明旧派发和 libvirt 迁移任务已结束，目标没有残留域定义或自动启动路径。独立审批人使用当前**迁移版本**和 `evidence_sha256` 提交终止。控制面保留原归属和审计回执，之后可继续使用原有故障疏散流程。

```bash
cloud-manager kvm abort-live-migration TENANT PROJECT SITE VM MIGRATION MIGRATION_REVISION < evidence.json
```

## 自有 KVM 故障疏散

执行 `cloud-manager migrate` 应用 `0126_kvm_evacuation`。源宿主机失联且仍可能保留原域时，站点人员先通过带外手段确保旧宿主机及其网络不能对外运行，并由独立审批人确认该次隔离。管理员核对已经存在的可信备份、可恢复时间点和源 VM 身份。流程支持已有运行或停机历史的 VM，要求源放置仍绑定。

管理员使用原放置接口申请目标容量，在放置正文中填写 `evacuation_vm_id` 和 `required_host`，沿用源 VM 的网络和 CPU、内存及磁盘规格。平台保留源 IPv4 到审批提交，目标预留只占容量。向 `/vms/{vm}/cold-migration` 提交目标预留、备份、证据，以及已独立确认的 `source_fence_generation`。独立审批再次核对源隔离和目标代次。事务同时转移 VM ID、IPv4 及 MAC，保留原启动卷，并为目标代理入队。即使地址池没有空闲地址，也能使用原地址恢复。

应用 `0127_kvm_evacuation_placement` 后，疏散申请可省略 `target_placement_id`，由控制面在其他故障域内选择可用宿主机。控制面沿用源网络与资源规格，核对目标代理授权、容量观测及剩余容量，并将目标放置与待审批申请同事务写入。候选宿主机须可取得已登记的备份。默认预留 15 分钟，收据包含 `target_host`、`target_placement_id` 和 `automatic_placement=true`。同一申请重试时继续省略目标预留。审批拒绝会释放自动预留。若没有可用目标或候选正被其他事务占用，申请返回 409。预留过期时，拒绝原申请后用新迁移 ID 提交，控制面重新选择目标。

需要控制面验证备份可达时，在单项冷迁移请求、批次的每项或疏散预案的每项设置 `require_verified_backup: true`。自动选址只接受同时具备足够容量和当前回执的目标，显式目标也要通过回执校验。审批时再次核对当前回执，失效则返回 409。自动预案在没有合格目标时记录 `verified_target_unavailable` 并重试。目标代理在实际暂存启动卷时仍校验文件字节。

控制台从当前已确认隔离的 VM 发起单机疏散，可自动选址或由管理员指定目标。申请绑定当前隔离代次，并可要求有效的备份校验回执。批准后到原宿主机的隔离工作台登记疏散源端清理证据。

源宿主机保持隔离，直到站点人员确认原域和自动启动配置已清除、遗留网络映射已清理，并确保原域无法再次接入。独立审批人以当前宿主机 `If-Match` 向源宿主机的 `/fence/cleanup` 提交 `vm_id`、`migration_id` 和现场清理证据的 `evidence_sha256`。在该隔离代次内，`GET /fence/work` 将未完成清理的疏散显示为 `cleanup_required`，并提供 `evacuation_id`。所有阻塞清除后，仍需完成原宿主机重新接入审批及新的容量上报。

站点可在疏散后使用签名归档核对隔离、备份数据恢复、源端清理、原 IPv4 和 MAC 转移以及 RPO/RTO。见 [KVM 故障疏散签名验收](../acceptance/virtualization.md#kvm-故障疏散签名验收)。

```bash
cloud-manager kvm reserve TENANT PROJECT SITE EVACUATION_KEY < target-placement.json
cloud-manager kvm request-cold-migration TENANT PROJECT SITE VM REVISION < evacuation.json
cloud-manager kvm review-cold-migration TENANT PROJECT SITE VM REVISION < review.json
cloud-manager kvm list-host-fence-work TENANT PROJECT SITE SOURCE_HOST
cloud-manager kvm confirm-evacuation-cleanup TENANT PROJECT SITE SOURCE_HOST HOST_REVISION < cleanup.json
```

### 宿主机批量疏散

应用 `0128_kvm_evacuation_batches`。项目管理员向源宿主机的 `/fence/evacuation-batches` 提交 `batch_id`、`source_fence_generation` 和 `items`，并用强 `If-Match` 提交当前宿主机版本。一个批次可包含 1 至 16 台已确认属于该宿主机的 VM，`items` 每项填写 `vm_id`、`vm_revision`、`image_id` 和 `evidence_sha256`。

控制面按清单顺序在其他故障域内预留容量。任一项版本、备份或容量无效时，整个事务回滚，批次和预留都不会生成。成功返回 202、批次地址和各 VM 的迁移 ID。重试使用原宿主机版本和相同清单，包含相同顺序。项目成员可查询原批次地址，查看当时受理的全部 VM 及当前审批和现场清理状态。

项目管理员可通过 `GET /fence/evacuation-candidates` 读取该宿主机的候选 VM 和提交所需的 `host_revision`、`source_fence_generation`。响应的 `mode` 表明可以登记预案（`plan`）、申请批次（`batch`）或当前仅可查看历史（`unavailable`）。候选快照包含 VM 版本、网络和磁盘预算。服务在提交时重新校验宿主机、VM、备份及目标容量。

具有项目查看权限的成员可使用 `GET /fence/evacuation-batches` 和 `GET /fence/evacuation-plans` 读取当前宿主机的历史摘要，按受理时间倒序查询。候选和两个历史列表默认 50 条，最多 100 条，使用同一列表上一页的 `next` 作为 `after`。

独立审批人沿用单 VM 迁移审批逐台批准或拒绝。批准后才转移原 IPv4 并允许目标代理按备份恢复。拒绝会释放该项的自动预留。源宿主机重新接入仍需核对每台已疏散 VM 的源端清理证据。

```bash
cloud-manager kvm request-evacuation-batch TENANT PROJECT SITE SOURCE_HOST HOST_REVISION < batch.json
cloud-manager kvm get-evacuation-batch TENANT PROJECT SITE SOURCE_HOST BATCH_ID
```

### 隔离确认后自动提交疏散预案

应用 `0129_kvm_evacuation_plans` 后，用同一套 PostgreSQL 连接配置启动 `cloud-manager kvm-evacuation-controller`。多个控制器副本可共享一个任务表。进程只需数据库连接配置，站点人员仍负责带外隔离并由独立审批人提交 `confirm`。

项目管理员可在宿主机正常或隔离待确认时，向其 `/fence/evacuation-plans` 提交 `plan_id` 和 1 至 16 项与批量疏散相同的 `items`，并附当前宿主机 `If-Match`。预案绑定隔离代次、申请人的项目授权版本和各 VM 的版本及已登记备份。同一宿主机的多个预案可分别覆盖不同 VM。用同一个 `plan_id`、原宿主机版本和相同清单可查询登记结果。变更清单时先取消旧预案，再使用新 ID 登记。

隔离确认与激活预案同事务写入。控制器再次核对隔离代次、当前授权、VM 和备份，随后原子受理批次。项目成员通过预案的 `batch_id` 查询各 VM 的待审批申请，独立审批人逐台审核。出现容量不足、源宿主机正在申请重新接入或暂时的数据库写入失败时，控制器每 30 秒重试。查询中的 `last_result` 和 `next_attempt_at` 表明等待原因及下次执行时间。授权、源代次或 VM 状态变化导致终止时，先查看失败原因，再重新核对现场状态。已确认隔离的宿主机可使用手工批次接口提交修订后的方案。

批次受理后，目标预留有效期为 15 分钟。超过有效期的申请由独立审批人拒绝后，可按当前状态重新提交手工批次。

```bash
cloud-manager kvm-evacuation-controller
cloud-manager kvm arm-evacuation-plan TENANT PROJECT SITE SOURCE_HOST HOST_REVISION < plan.json
cloud-manager kvm get-evacuation-plan TENANT PROJECT SITE SOURCE_HOST PLAN_ID
cloud-manager kvm cancel-evacuation-plan TENANT PROJECT SITE SOURCE_HOST PLAN_ID
```

实际停机一致性备份、恢复后的访客数据、物理网络连通、带外隔离及真实 NFSv4 故障恢复仍需现场验收。实时迁移需在实际 KVM 双宿主机量测访客停顿、数据完整性和中途断连恢复。保留卷清理需在实际 libvirt 池及 NFS 服务端验证删除、目录刷新和容量归还。
