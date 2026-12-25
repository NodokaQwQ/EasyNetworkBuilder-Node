# ENB Node

ENB Node 上报服务器指标、执行网络探测、运行代理内核，并处理已授权的远程操作。项目基于 [Lite-Plus-agent](https://github.com/nuomiiiii/Lite-Plus-agent)，使用 [GPLv3](LICENSE)。

## ENB 部署与升级

在「虚拟内网」配置目标 SSH、核实指纹并部署 Node，安装目录为 SSH 登录用户的 `~/enb/node`，镜像内程序为 `/app/node`。版本和镜像从 ENB 稳定清单选择。

权限在「权限与宿主机管理」中分别配置。应用 Node 权限会重建容器；日常宿主机容器操作使用在线 Node，部署维护使用独立 SSH。

- [首次部署](../deploy/easytier/README.md)
- [权限与宿主机管理](../deploy/easytier/PERMISSIONS.md)
- [升级 Node](../deploy/updater/NODE.md)
- [版本与兼容路径](../releases/README.md)

受管镜像通过 ENB 升级流程更新。以下安装脚本、迁移命令和版本表保留为 **Lite-Plus-agent 上游兼容参考**，适用于相应上游部署。

---

## 上游文档：Lite-Plus-agent

上游 Agent 支持跨平台监控、远程终端、文件与命令、Cloudflare Access、在线配置回执和双内核节点管理。

导入文档记录的上游稳定版本：`0.2.1.1`。

该上游版本使用 MCP 时，Lite 需为 2.3.3 或更高版本；ENB 兼容要求以稳定清单为准。

## 上游安装与迁移参考

### 脚本安装

请优先使用 Lite-Plus 后台“添加节点”生成的一键部署命令，命令会自动带入面板地址、节点 Token 和所选安装配置。

也可以直接调用安装脚本：

```bash
bash <(curl -sL https://raw.githubusercontent.com/nuomiiiii/Lite-Plus-agent/main/install.sh) \
  --endpoint "https://example.com" \
  --token "your-token" \
  --enable-remote-control=false
```

安装脚本支持 Linux、macOS 和 FreeBSD，并可通过 `--install-dir`、`--install-service-name`、`--install-ghproxy`、`--install-version` 调整安装过程。需要开启远程控制时，把 `--enable-remote-control=false` 换成 `--enable-remote-control`。

### 从 komari-agent 迁移

迁移现有 `komari-agent` 时，在原机器使用迁移脚本，保留原节点 Token。脚本安装 Lite-Plus-agent，确认新服务运行后卸载旧服务。已有 Lite-agent 使用上游部署指令升级时，会迁移到 `lite-plus-agent` 服务名和对应安装目录。

主控地址没变：

```bash
curl -sL https://raw.githubusercontent.com/nuomiiiii/Lite-Plus-agent/main/migrate.sh | sudo bash
```

主控换了新地址：

```bash
curl -sL https://raw.githubusercontent.com/nuomiiiii/Lite-Plus-agent/main/migrate.sh | sudo bash -s -- \
  --endpoint "https://lite.example.com"
```

Windows：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "iwr https://raw.githubusercontent.com/nuomiiiii/Lite-Plus-agent/main/migrate.ps1 -UseBasicParsing -OutFile 'migrate.ps1'; & .\migrate.ps1"
```

主控地址变化时追加 `--endpoint "https://lite.example.com"`，GitHub 访问需要代理时使用 `--install-ghproxy`。迁移保留原 Token、安装目录和服务名，以便识别并替换原服务。

Docker 请用原来的 `-e` `-t` 重建 Lite-Plus-agent 容器，不要在容器里跑迁移脚本。

### Docker

```bash
docker pull ghcr.io/nuomiiiii/lite-plus-agent:latest
```

也可以拉取固定版本：

```bash
docker pull ghcr.io/nuomiiiii/lite-plus-agent:0.2.1.1
```

容器的启动参数、宿主机目录挂载和节点 Token 请以 Lite 后台生成的部署命令为准。未禁用自动更新时，容器内的正式版会自行替换程序；也可以拉取新镜像并重建容器。

### 二进制运行

从 [Releases](https://github.com/nuomiiiii/Lite-Plus-agent/releases) 下载与系统和架构匹配的文件，赋予执行权限后启动：

```bash
chmod +x ./Lite-Plus-agent-linux-amd64
./Lite-Plus-agent-linux-amd64 \
  --endpoint "https://example.com" \
  --token "your-token" \
  --enable-remote-control=false
```

启用自动更新的二进制安装会检查稳定版，也可从上游面板发起更新。更新替换程序文件，沿用原启动参数和 Token。

## 主要能力

- 上报 CPU、内存、磁盘、网络、负载、进程、GPU、系统信息和累计流量等节点数据。
- 执行 Lite 下发的延迟监测、任务和批量命令。
- 支持独立远程终端、窗口尺寸同步、目录浏览、文件上传下载、文件与目录复制等远程管理能力。
- 支持从 Lite 在线热更新可下发配置，并回报当前生效配置和应用结果。
- 支持 Cloudflare Access Service Token；主连接、数据上报、任务结果和远程管理请求均可携带认证头。
- 支持 v2 协议压缩、IPv4/IPv6 连接偏好、自定义 DNS、公网 IP 自动探测（24 小时缓存，失败时回退上次成功值）和网卡筛选。

Node `0.4.6` 起，公网 IPv4/IPv6 由 Node 自行探测并缓存 24 小时；探测失败时继续上报最后一次成功值，旧部署中遗留的 `AGENT_CUSTOM_IPV4` / `AGENT_CUSTOM_IPV6` 仅作为从未探测成功时的回退。

## 远程管理与安全

- Agent 只主动连接配置的 Lite Server，不监听公网控制端口。
- 远程终端、文件管理和远程命令由节点本地开关控制：`--enable-remote-control` / `remote_control_enabled`。Lite 后台一键安装会明确写入开启或关闭；没勾选时写入 `--enable-remote-control=false`。
- 已安装节点如果只有 `-e -t`、从未写过 `--disable-web-ssh`，升级后远程控制保持开启。旧配置里的 `disable_web_ssh` 会迁成 `remote_control_enabled`。
- 远程终端和文件管理继续受站点「允许远程管理」、管理员登录、2FA 和一次性票据保护。节点未启用远程控制时，终端、文件和 exec 都会被拒绝。
- 文件操作会拦截符号链接、文件系统根目录、复制到自身、目标已存在等危险情况；列表支持分页，上传下载有并发和大小上限。

> 从 `2.1.6` 或更早版本升级时，如果节点仍使用旧 Token，应先升级 Lite Server/Web，再在后台轮换节点 Token，并在 24 小时内重新执行该节点的部署命令。仅等待 Agent 自动更新不会替换服务或容器中的 Token。

## 配置方式

Agent 参数可以通过 JSON 配置文件、环境变量或命令行参数传入。

使用环境变量：

```bash
export AGENT_ENDPOINT="https://example.com"
export AGENT_TOKEN="your-token"
./Lite-Plus-agent
```

使用 JSON 配置文件：

```bash
./Lite-Plus-agent --config ./config.json
```

`config.json` 示例：

```json
{
  "endpoint": "https://example.com",
  "token": "your-token",
  "interval": 3,
  "disable_auto_update": false,
  "remote_control_enabled": false,
  "ignore_unsafe_cert": false
}
```

配置优先级从低到高为：**默认值 < JSON 配置文件 < 环境变量 < 明确传入的命令行参数**。

常用配置项：

| JSON 字段 | 环境变量 | 命令行参数 | 说明 |
| --- | --- | --- | --- |
| `endpoint` | `AGENT_ENDPOINT` | `--endpoint`, `-e` | Lite 面板地址 |
| `token` | `AGENT_TOKEN` | `--token`, `-t` | 节点 Token |
| `interval` | `AGENT_INTERVAL` | `--interval`, `-i` | 数据采集间隔，单位秒 |
| `disable_auto_update` | `AGENT_DISABLE_AUTO_UPDATE` | `--disable-auto-update` | 禁用自动更新 |
| `remote_control_enabled` | `AGENT_REMOTE_CONTROL_ENABLED` | `--enable-remote-control` | 启用远程终端、文件和命令；新装请显式写 `true` 或 `false` |
| `ignore_unsafe_cert` | `AGENT_IGNORE_UNSAFE_CERT` | `--ignore-unsafe-cert`, `-u` | 忽略不安全证书 |
| `max_retries` | `AGENT_MAX_RETRIES` | `--max-retries`, `-r` | 最大重试次数 |
| `reconnect_interval` | `AGENT_RECONNECT_INTERVAL` | `--reconnect-interval`, `-c` | 重连间隔，单位秒 |
| `info_report_interval` | `AGENT_INFO_REPORT_INTERVAL` | `--info-report-interval` | 基础信息上报间隔，单位分钟 |
| `include_nics` | `AGENT_INCLUDE_NICS` | `--include-nics` | 仅统计指定网卡，逗号分隔，支持通配符 |
| `exclude_nics` | `AGENT_EXCLUDE_NICS` | `--exclude-nics` | 排除指定网卡，逗号分隔，支持通配符 |
| `include_mountpoints` | `AGENT_INCLUDE_MOUNTPOINTS` | `--include-mountpoint` | 仅统计指定挂载点，分号分隔 |
| `month_rotate` | `AGENT_MONTH_ROTATE` | `--month-rotate` | 流量重置日，`0` 为禁用，或填写 `1` 至 `31` |
| `memory_include_cache` | `AGENT_MEMORY_INCLUDE_CACHE` | `--memory-include-cache` | 内存使用量包含缓存和缓冲区 |
| `memory_report_raw_used` | `AGENT_MEMORY_REPORT_RAW_USED` | `--memory-exclude-bcf` | 使用排除 buffer/cache/free 的原始内存口径 |
| `enable_gpu` | `AGENT_ENABLE_GPU` | `--gpu` | 启用详细 GPU 监控 |
| `custom_ipv4` | `AGENT_CUSTOM_IPV4` | `--custom-ipv4` | 自定义回退 IPv4 地址（自动探测从未成功时使用） |
| `custom_ipv6` | `AGENT_CUSTOM_IPV6` | `--custom-ipv6` | 自定义回退 IPv6 地址（自动探测从未成功时使用） |
| `get_ip_addr_from_nic` | `AGENT_GET_IP_ADDR_FROM_NIC` | `--get-ip-addr-from-nic` | 从网卡获取上报 IP 地址 |
| `auto_discovery_key` | `AGENT_AUTO_DISCOVERY_KEY` | `--auto-discovery` | 旧自动发现兼容字段；已有节点可继续上报，离线时重新配置部署。 |
| `cf_access_client_id` | `AGENT_CF_ACCESS_CLIENT_ID` | `--cf-access-client-id` | Cloudflare Access Service Token Client ID |
| `cf_access_client_secret` | `AGENT_CF_ACCESS_CLIENT_SECRET` | `--cf-access-client-secret` | Cloudflare Access Service Token Client Secret，必须与 Client ID 同时配置 |
| `custom_dns` | `AGENT_CUSTOM_DNS` | `--custom-dns` | 自定义 DNS 服务器 |
| `protocol_version` | `AGENT_PROTOCOL_VERSION` | `--protocol-version` | 上报协议版本，仅支持 `2` |
| `disable_compression` | `AGENT_DISABLE_COMPRESSION` | `--disable-compression` | 禁用 v2 传输压缩 |
| `prefer_ip_version` | `AGENT_PREFER_IP_VERSION` | `--prefer-ip-version` | 面板连接优先使用的 IP 版本，可选 `4` 或 `6` |

完整参数可运行：

```bash
./Lite-Plus-agent --help
```

## 在线配置下发

在兼容的 Head 中，可在线修改以下采集配置：

- 数据采集间隔 `interval`
- 流量重置日 `month_rotate`
- 包含网卡 `include_nics`
- 排除网卡 `exclude_nics`
- 包含挂载点 `include_mountpoints`
- 内存缓存统计口径 `memory_include_cache`
- 详细 GPU 监控 `enable_gpu`

Node 上报当前生效配置和应用结果：成功为 `applied`，失败为 `failed`，并附配置版本和原因。状态按最新版本合并；离线期间有多次修改时，回连后应用最新配置。

在线配置会校验取值，其中采集间隔为 `1` 至 `3600` 秒；流量重置日为 `0` 或 `1` 至 `31`。文本配置会拒绝控制字符和超长内容。

以下选项用于安装配置，修改后需更新本地启动设置并重启：

1. 启用远程控制 `remote_control_enabled`
2. 忽略不安全证书 `ignore_unsafe_cert`
3. 禁用自动更新 `disable_auto_update`
4. 从网卡获取 IP `get_ip_addr_from_nic`
5. GitHub 代理
6. 安装目录
7. 服务名

在线配置与状态同步：Lite 需升级至 Lite 2.3.1 或更高版本。

## 上游二进制自动更新

兼容二进制的源码默认更新源为 `nuomiiiii/Lite-Plus-agent`，下载与系统和架构匹配的 `Lite-Plus-agent-*` 文件。ENB 受管镜像禁用此路径，使用 ENB 稳定清单更新容器。

以下任一方式可禁用自动更新：

- 命令行：`--disable-auto-update`
- 环境变量：`AGENT_DISABLE_AUTO_UPDATE=true`
- JSON 配置：`"disable_auto_update": true`

上游 `2.2.0.1` 修复了自动更新开关的配置优先级，明确设置的 `true` / `false` 按配置生效。

## Cloudflare Access

Client ID 与 Client Secret 必须成对配置，可以选择命令行参数、环境变量或 JSON 配置文件。凭据只保存在 Agent 所在节点，Lite Server 与 Lite Web 不保存 Cloudflare Access Service Token。

```bash
./Lite-Plus-agent \
  --endpoint "https://example.com" \
  --token "your-token" \
  --cf-access-client-id "your-client-id" \
  --cf-access-client-secret "your-client-secret"
```

## 上游历史版本

| 版本 | 主要内容 |
| --- | --- |
| `0.2.1.1` | 优先热更新用户配置。修复 sing-box Hysteria2 / TUIC 出站 TLS 指纹兼容、入站顺序、未确认用量保存、到期与额度状态恢复、在线 IP 清理、服务防护日志跟随和证书路径校验。 |
| `0.2.1.0` | 优先热更新用户配置。修复入站顺序、未确认用量保存、到期与额度状态恢复、在线 IP 清理、服务防护日志跟随和证书路径校验。 |
| `0.2.0.0` | 新增服务防护；修复小内存空载开销、配置重载失败后的额度处理、空主控地址下的防火墙维护、Shadowsocks TCP 连接清理、双栈监听，以及防护规则初始化和重启重复问题。 |
| `0.0.3.2` | 支持主控下发线路到落地的转发，可选主备、负载和直连回退；修复 sing-box Hysteria2 / TUIC / Shadowsocks 与公网 TLS Trojan / VMess 用量统计。 |
| `0.0.3.1` | 降低防火墙守护负载，修正 IPv4 放行规则下的 IPv6 链检查；修复 sing-box 配额与吊销生效，以及 HTTP 入站登录名更新。 |
| `0.0.3.0` | 汇总 0.0.2 的 Linux 入站接管与后续修复。挂到本机入站时放行只写在 Plus 自己的链里，不再在主机入站上重复一份。 |
| `0.0.2.9` | 修复入站放行规则反复写入导致系统负载升高。 |
| `0.0.2.8` | 修复入站规则写入及仅有回环／链路本地地址时的双栈处理，减小安装包和空载开销。 |
| `0.0.2.7` | 修复在线 IP 限制下的出站地址族选择及 UDP IPv4 / IPv6 出站。 |
| `0.0.2.6` | 修复在线 IP 限制下的 UDP 出站。 |
| `0.0.2.5` | 支持后台安装 nftables，修复默认拒绝与新放行规则的顺序；Shadowsocks 出站可选择 TCP、UDP 或两者。 |
| `0.0.2.4` | 支持后台安装 nftables，修复默认拒绝与新放行规则的顺序；Shadowsocks 出站可选择 TCP、UDP 或两者。 |
| `0.0.2.3` | 支持后台安装 nftables，修复默认拒绝与新放行规则的顺序；Shadowsocks 出站可选择 TCP、UDP 或两者。 |
| `0.0.2.2` | Shadowsocks 入站可选择 TCP、UDP 或 TCP, UDP。sing-box 的 UDP 入站可打开 UDP 分片，默认关闭。 |
| `0.0.2.1` | 修复「同时放行该端口」重复写入防火墙规则。 |
| `0.0.2.0` | Linux 入站由 Plus 接管：已有 iptables-nft 入站时进同一张表，只有 nft inet filter 时接到同一条 input 链，干净机器走 nft；ufw / firewalld 走各自后端。 |

完整发布记录和升级说明请查看 [GitHub Releases](https://github.com/nuomiiiii/Lite-Plus-agent/releases)。
