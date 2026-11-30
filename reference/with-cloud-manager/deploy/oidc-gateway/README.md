# 云管控制台 OIDC 网关

此配置让 Nginx 和 OAuth2 Proxy 运行在云管 Compose 入口所在主机。浏览器连接 Nginx 的公开 HTTPS 地址。Nginx 向本机回环上的 OAuth2 Proxy 验证会话，再使用客户端证书连接云管回环入口。OAuth2 Proxy 以通用 OIDC 模式与企业身份提供方交换授权码。

## 装配

1. 按[云管多副本浏览器入口](../../README.md#compose-多副本浏览器入口)启动服务。默认入口监听主机 `127.0.0.1:8096`。入口的服务端证书须包含 Nginx 配置中 `proxy_ssl_name` 指定的 DNS SAN。入口配置的 `CLOUD_MANAGER_CONSOLE_PROXY_DNS` 和 CA 须匹配 Nginx 连接入口所用的客户端证书。
2. 复制 [Nginx 虚拟主机](nginx.conf)到 Nginx 的 `http` 配置段。替换示例公开域名、上游证书名称和证书路径。使用带 `http_auth_request_module` 的 Nginx，且安装公开站点证书、Nginx 的入口客户端证书和用于验证入口的 CA。私钥由相应服务身份读取。
3. 复制 [OAuth2 Proxy 配置](oauth2-proxy.cfg.example)。登记机密 OIDC 客户端、准确的 HTTPS 回调 `/oauth2/callback` 和 S256 PKCE。将发行者、客户端 ID、允许的邮箱域和回调更新为本环境配置。API 的 `CLOUD_MANAGER_CONSOLE_ORIGIN` 与公开 HTTPS 源一致，`CLOUD_MANAGER_CONSOLE_ISSUER` 与发现文档中的发行者一致。安装只含客户端密钥且无尾换行的 `client.secret`，以及使用密码学安全随机源生成的 32 字节二进制 `cookie.secret`。文件权限应仅允许服务身份读取。
4. 用 `oauth2-proxy --config /etc/cloud-manager/oidc-gateway/oauth2-proxy.cfg --config-test` 和 `nginx -t` 验证配置，再由各自服务管理器启动。OAuth2 Proxy 保持在 `127.0.0.1:4180`，由 Nginx 转发认证相关请求。使用[受维护的 Nginx](https://nginx.org/en/download.html)和[OAuth2 Proxy](https://github.com/oauth2-proxy/oauth2-proxy/releases)版本。
5. 确认 OIDC 网关和入口已更新，再在所有 API 副本的 `api.env` 设置 `CLOUD_MANAGER_CONSOLE_SESSION_BINDING=proxy-subject` 并重建 API 容器。启用后，API 会将当前 OIDC 主体与共享数据库中的会话主体比对。

通用 OIDC 从签名 ID Token 读取 `sub` 和 `email`，分别用于云管主体绑定和邮箱域校验。配置启用 nonce 验证。Nginx 从内部认证子请求提取 `X-Auth-Request-User`，为云管登录、会话读取、退出和 `/v1/` 下的浏览器请求设置 `X-CMP-Subject`，其中包括原生控制台 WebSocket 的初始升级请求。公开页面失去 OIDC 会话时进入登录，API 请求返回 401，客户端提交的身份头会被覆盖。模板禁用认证子请求续期，需要续期时应先验证所有会话 Cookie 的回传。CLI 通过独立的 Bearer API 入口访问。 [OAuth2 Proxy 配置](https://oauth2-proxy.github.io/oauth2-proxy/configuration/overview/) [OIDC 会话声明映射](https://github.com/oauth2-proxy/oauth2-proxy/blob/v7.15.6/providers/provider_data.go)

## 上线前验收

- 打开带项目和视图查询参数的 `/console`，完成企业登录后确认回到原页面。使用邮箱不同于 `sub` 的测试用户，确认本地项目属于登记的 `issuer + sub`。
- 带伪造的 `X-CMP-Subject` 访问登录接口，分别验证无 OIDC 会话时拒绝、有会话时只建立已认证用户的云管会话。直接访问 `/oauth2/auth` 和内部认证路径应得到 404。
- 保留前一个云管 Cookie 并更换 OIDC 用户。读会话、发起业务请求和退出旧会话均应返回 401。使用新用户重新登录后，验证旧 Cookie 已撤销。
- 验证跨租户读取为 403，源校验和 CSRF 通过后可退出。退出云管会话后可从 `/oauth2/sign_out` 退出网关，企业身份提供方会话按其自身机制退出。
- 在实际入口打开原生控制台和操作事件流，检查 WebSocket 双向帧及 SSE 及时刷新。覆盖副本切换、撤销授权、证书名称不匹配和身份提供方不可用。
