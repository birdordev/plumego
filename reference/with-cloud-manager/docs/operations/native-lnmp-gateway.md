# 原生 LNMP 站点接入 Caddy

Caddy 和连接器与原生 LNMP 服务运行在同一台 Linux 主机上。先按[原生 LNMP 发布流程](application-delivery.md#从应用交付审批原生-lnmp-发布)激活一个版本，确认站点通过 `/readyz`。连接器需要以 root 读取已安装的 systemd 单元和站点配置。

在网关 profile 的 `sites` 中为域名登记原生站点制品。三个字段沿用原生 LNMP 激活配置中的制品引用。

```json
{
  "domain": "native.example.test",
  "native_lnmp": {
    "site_profile": "/srv/sites/native/private/v1.json",
    "bundle": "/srv/sites/native/private/bundle-v1",
    "receipt_sha256": "<receipt.json 的 SHA-256>"
  }
}
```

每个域名指定一种来源。Compose 站点使用原有的 `bundle` 字段。多个域名可引用同一原生 LNMP 制品。连接器拒绝不同站点共用同一个回环监听端口，包括已登记原生站点的 MySQL 端口。Nginx 的上游地址和探针由制品确定。

对已手工配置且路由指向该站点的域名，在站点配置里设置 `"lifecycle": "adopt"`。将配置文件登记在连接器的 `gateway_release_profiles`，从「应用交付 → 网关发布与接管」选择版本、预检并提交独立审批。预览列出要接管的域名。接管只变更路由归属标识，要求当前路由与候选的上游、匹配条件和访问规则一致。执行前，连接器核对制品、已安装配置、systemd 启动代次和站点就绪状态，并在同一个原生 LNMP 锁内提交路由更新。站点已升级时，先更新网关配置中的制品引用。

继续使用 CLI 时，将配置登记在 `gateway_profiles`，运行 `site-delivery gateway-plan -gateway "$profile" -id "$operation"`，再把计划导入「应用交付」审批。两条入口共用现场路由检查。

按[证书绑定](site-certificate-binding.md)或 [ACME 配置](site-certificate-acme.md)管理已纳管域名的 HTTPS。启用了 `nginx_reload` 的站点会在就绪响应中提供 Nginx 版本标记，网关通过 HTTPS 验证标记与已登记制品一致。

摘除域名入口时设置 `"lifecycle": "retire"` 和 `retire_domains`，将其他域名保留在 `sites`，再提交审批。该操作只控制 Caddy 域名入口，原生服务和数据仍由站点保留。需要恢复域名时，按当前活动版本生成新的路由计划。

## 原生发布配置差异

「应用交付 → 原生 LNMP 发布」的预检和审批页显示实际变更的配置类别，包括文档根、配置目录、Nginx／PHP-FPM／MySQL 配置与服务单元、结构化访问日志、运行时二进制和 PHP 设置。文件路径与配置原文留在站点。

变更类别随计划摘要一起审批，执行时按两份制品重新计算。先更新 API 和控制台，再更新连接器和生成计划的 CLI。已提交的旧计划可以按原摘要继续处理。

## 原生发布执行回执

命令行原生发布在生成计划和执行前都核对当前版本的已安装制品、systemd 启动代次及业务就绪。平滑重载还要收到当前 Nginx 版本标记。若当前版本返回 503、配置有漂移，或首次安装发现同名 systemd 单元仍存在，命令会拒绝发布。请先恢复当前版本或核对遗留单元，再生成计划。

「应用交付」的操作单显示通过就绪检查的实际版本、制品摘要和服务启动代次摘要。站点启用 Nginx 平滑重载时，回执还显示业务就绪响应中的 Nginx 版本标记。自动回退成功后，回执显示恢复运行的旧版本；首次安装失败并撤下新增单元时没有活动版本证据。

回执区分执行结束后的核验和执行租约失效后接管者的只读核验。平滑重载的执行回执须与预检绑定的服务启动代次一致。只读核验反映接管时观察到的实际运行状态。先更新 API 和控制台，再更新站点连接器。已有回执仍可查看。

新生成的计划将就绪证据要求绑定到审批摘要。发布成功或回退到原有版本时，服务端必须收到与计划一致的版本及核验回执后才结案。首次安装失败并撤下新增单元时没有需恢复的旧版本。早期已签发计划沿用原回执规则和审批摘要。

新生成的首次安装计划还绑定撤回核验。撤回后，连接器从磁盘和 systemd 确认 Nginx、PHP-FPM 和 MySQL 三个站点单元已不存在，且没有运行或排队任务。回执标注候选制品及主机启动基线，配置目录、网站内容和数据库文件继续保留。回执丢失时，新的观察租约可在同一主机启动代次只读核对当前单元状态。只读确认表示安装当前未生效，无法证明先前执行过哪些命令。主机已重启、单元残留或任务状态不明确时，操作继续待核对。

已有版本的发布或回滚丢失执行回执时，观察租约先核对候选版本。若候选版本未通过检查，再核对计划中的旧版本、制品、已安装配置及业务就绪。平滑重载还要匹配原审批绑定的启动代次。核验通过时，操作以「原版本仍在服务」结案，回执保留实际版本和制品摘要，并标记只读观察。两份制品都无法通过核验时，操作继续待核对。

## 原生站点访问统计

在原生 LNMP 站点 profile 中设置 `"structured_access_log": true`。已有站点通过一次有独立配置目录的审批发布启用，随后保留该选项即可继续使用 Nginx 平滑重载。systemd 为 Nginx 服务创建权限为 `0700` 的 `/var/log/plumego-lnmp-<站点名>-nginx`，访问日志写入其中的 `access.jsonl`，权限为 `0600`。目录和文件在服务重启后保留。将工作区、文档根目录、数据库及发布制品和日志目录独立存放。 [systemd 日志目录说明](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#RuntimeDirectory=)

在连接器的 `website_traffic` 中登记该文件的绝对路径，`format` 设为 `nginx`。按业务配置路由标签，再在「连接器详情 → 网站访问统计」查看趋势和告警。原始日志记录 URI 路径、状态、时延和流量。浏览器请求的查询参数、客户端 IP、Cookie 和授权头均不写入该文件。 [访问统计设置](../inventory/local-connectors.md#网站访问统计)

用站点的日志轮转策略限制保留时间和磁盘占用。将活动日志重命名为 `access.jsonl.1` 后，使用 `systemctl kill --kill-whom=main --signal=USR1 plumego-lnmp-<站点名>-nginx.service` 让 Nginx 打开新文件。保留近期未压缩的轮转文件，供连接器读完后切换。退役或关闭该选项后，日志按站点的保留策略处理。 [Nginx 日志轮转说明](https://nginx.org/en/docs/control.html#logs)

在已准备 systemd、Nginx、PHP 8.3 FPM、PHP MySQL 扩展和 MySQL 8 的专用测试环境中，以 root 运行下列命令。`TMPDIR` 使用 root 持有、权限为 `0755` 的独立目录，供带 `PrivateTmp` 的服务读取配置及站点内容。

```sh
TMPDIR=/var/lib/plm-lnmp-test CMP_TEST_NATIVE_LNMP_APPROVAL=1 \
  CMP_TEST_DELIVERY_CADDY=/path/to/caddy \
  go test ./app/localruntime -run '^TestLiveNativeLNMPReleaseApproval$' -count=1 -v
```

用例通过网页使用的候选目录、预检与 Worker 验证原生接管，覆盖旧制品、批准后配置漂移、拒绝授权和 HTTPS 只读对账。另验证原生发布、证书切换、原生升级后重做审批及仅摘除选定域名。启用 `CMP_TEST_NATIVE_LNMP_TRAFFIC=1` 验证结构化日志权限、查询参数省略、服务重启和 `USR1` 轮转，Caddy 对这个专项可选。启用 `CMP_TEST_NATIVE_LNMP_RECOVERY=1` 可同时验收[联合恢复点](native-lnmp-recovery.md)。单独运行并启用 `CMP_TEST_NATIVE_LNMP_RECLAIM=1` 可验收[退役和到期回收](native-lnmp-retirement.md#保护期后的自动回收)。

MySQL 的发行版 AppArmor 策略可能只允许默认数据目录。为实际站点数据目录、同级的初始化暂存目录 `.lnmp-*` 和专属 MySQL socket 目录配置局部规则，由站点管理员加载策略。在上述隔离夹具中，使用 `/etc/apparmor.d/local/usr.sbin.mysqld` 增加以下规则，再运行 `apparmor_parser -r /etc/apparmor.d/usr.sbin.mysqld`。生产站点按实际路径缩小范围，保持 AppArmor 强制模式。

```text
  /var/lib/plm-lnmp-test/ r,
  /var/lib/plm-lnmp-test/** rwk,
  /run/plumego-lnmp-approval-fixture-mysql/ r,
  /run/plumego-lnmp-approval-fixture-mysql/** rwk,
```

若初始化返回进程退出状态，使用 `journalctl -k` 核对与 MySQL 相关的 AppArmor 拒绝记录。初始化错误包含阶段和进程状态，MySQL 的原始诊断输出可能包含 SQL 或凭据，因此只在站点安全环境排查。

要验证两个 PHP 版本并行，在同一台专用环境准备 PHP 8.3 FPM 和带内建 `mysqli`、`mysqlnd`、OpenSSL 的 PHP 8.4 FPM。保留系统的 `www-data` 和 `mysql`，为第二个站点准备独立的 `plm-www` 和 `plm-mysql` 系统账号。若启用 AppArmor，为 `php-first` 和 `php-second` 的 `/run/plumego-lnmp-<站点名>-mysql/` 增加与上述夹具相同的局部规则。运行下列用例，核对两站点的 PHP 版本及各自的 MySQL 库，并验证升级和回滚期间另一站点的三项服务启动代次保持一致。

```sh
TMPDIR=/var/lib/plm-lnmp-test CMP_TEST_NATIVE_LNMP_ALTERNATE_PHP=/path/to/php84/php-fpm \
  go test ./app/localruntime -run '^TestLiveNativeLNMPParallelPHPVersions$' -count=1 -v
```

在隔离的 root Linux 环境，可用 `CMP_TEST_NATIVE_NGINX=/usr/sbin/nginx go test ./app/delivery -run '^TestLiveNativeNginxReloadDrainsAndRollsBack$' -count=1 -v` 验证 Nginx 平滑重载。用例在配置已替换但校验清单尚未更新时续办，向真实 Nginx 主进程发送 HUP，核对旧流式请求完整结束、新连接读到新版。随后重试已生效的计划，核对主进程只收到一次 HUP。另一次在 HUP 生效后模拟中断，确认新版持续返回 503 时仅发送回退所需的 HUP，恢复前一版配置和校验清单。此用例用进程号模拟服务启动代次，并单独注入代次变化、配置和单元文件偏差，验证续办被拒绝。上面的完整 LNMP 演练用于核验 systemd、PHP-FPM、MySQL 和网关的联动。

在带 systemd 的专用 Linux 环境，以 root 运行 `CMP_TEST_NATIVE_LNMP_RUNTIME_FENCE=1 go test ./app/delivery -run '^TestLiveNativeLNMPDirectApprovalChangesAfterSystemdRestart$' -count=1 -v`，验证同一服务的启动代次可稳定复算，且重启会使直执行摘要失效。完整 LNMP 演练会在保持服务进程存活的情况下让旧版本返回 503，验证命令行计划和已取得摘要的执行都拒绝发布并保留旧配置。恢复探针后，用例通过命令行完成平滑升级和回退。演练还会在写授权回调期间重启 MySQL，检查连接器重新读取现场状态后拒绝派发。

### 在控制台续办中断的平滑切换

连接器失联后先只读核对。已完整生效的新版可以按实结案。原版仍在服务且文件完整时，操作显示原版仍在服务。只有原操作已经取得写授权、计划要求就绪证据、配置或校验清单已有候选版内容，且现场的主机、服务代次和制品均匹配时，才可报告 `nginx_reload_pending`。核对本身不会发送 HUP。原生 LNMP 发布的只读核对最多运行 150 秒，中心预留 3 分钟，供连接器完成制品读取、业务探测和回执上报。

原租约到期后，由申请人以外的审批人在操作详情选择「批准继续切换 Nginx 配置」。中心保留原操作编号和计划摘要，废止旧租约。连接器须保留原本地操作日志，并使用新租约以 `resume-nginx-reload` 模式重新获取写授权。授权前后都检查现场，若已恢复为完整旧版则拒绝继续写入。续办时，如果新连接已经读到唯一的候选版标记，连接器会核对并补齐配置和校验清单，跳过重复 HUP。仍须通过独立的业务就绪检查，持续失败则回退。首次安装及重启式发布不支持这个操作。中心、控制台与连接器须同步升级。
