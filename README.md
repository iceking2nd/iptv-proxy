# iptv-proxy

[中文](#zh) | [English](#en)

<a id="zh"></a>

## 中文

面向「认证接口与组播接口分离」场景的 IPTV 组播转 HTTP 代理（兼容 udpxy 路径风格）。程序在 Linux 上通过 AF_PACKET raw socket 直接收发 DHCP、IGMP 与组播以太帧：认证接口通过 DHCP 获取租约或使用静态 IP 作为 IGMP 源 IP，组播接口负责收发 IGMP 与组播流量，HTTP 侧按需维护 IGMP 组成员关系并将组播 UDP 负载分发给多个客户端。

### 主要特性

- **认证接口与组播接口分离**：`auth.mode` 支持 `dhcp` 和 `static`。DHCP 通过 AF_PACKET 广播收发（接口无 IP 时也可工作），`static` 直接使用配置的 IPv4。组播接口通过 AF_PACKET raw socket（`ETH_P_ALL`，尝试加入混杂模式）收发帧，无需配置 IP。
- **可配置的 IGMP 发送接口**：IGMPv2 Membership Report / Leave 的源 IP 使用认证接口租约 IP（或静态 IP），源 MAC 可配置；`multicast.report_mode` 支持仅在组播接口、仅在认证接口或两个接口同时发送，相同接口会自动去重，适配 OLT/BNG 在认证 VLAN 上监听 IGMP 的场景。IGMP 帧携带 TTL=1、TOS=0xc0 与 Router Alert IP 选项。
- **udpxy 兼容 HTTP 接口**：`/udp/<multicast-ip>:<port>` 与 `/rtp/<multicast-ip>:<port>`（两者行为一致，不会剥离 RTP 头）。同一 `(group, port)` 的多个客户端复用一路订阅，慢客户端缓冲满时丢弃最旧负载，支持最大客户端数限制。
- **实时状态面板**：`/status` 既是内嵌的 Vue3 + Element Plus 前端页面，也是 WebSocket 端点；服务端按 `http.status_interval` 主动推送 JSON 快照，展示租约/静态 IP、客户端数、活跃会话与统计信息。前端构建产物通过 `go:embed` 打包进二进制。
- **容器友好**：认证、组播、LAN 分别接入独立的二层网络即可，无需把不同 VLAN 桥接到同一广播域，也无需 bridge filter 规避跨 VLAN 泛洪。
- **单文件静态二进制**：纯 Go 实现，无 cgo。**仅支持 Linux 运行**（依赖 AF_PACKET 与 ioctl）；非 Linux 平台仅提供返回 unsupported 的占位实现。

### 目录结构

```text
cmd/iptv-proxy/          命令行入口（cobra：-c/--config、--log-level、version 子命令）
internal/app/            组件装配、信号处理与优雅退出
internal/config/         配置加载（viper）与校验
internal/dhcp/           DHCPv4 客户端（DISCOVER/OFFER/REQUEST/ACK/RENEW/REBIND/RELEASE）与 Linux AF_PACKET 传输
internal/igmp/           IGMPv2 组成员管理、Query 响应、组播 UDP 分发
internal/packet/         Ethernet/VLAN/IPv4/UDP/IGMP 报文编解码与校验和
internal/proxy/          组播会话与订阅者管理（fan-out、慢客户端丢包、客户端上限）
internal/server/         HTTP 服务（udpxy 兼容接口、/status、/healthz、WebSocket 推送）
internal/netio/          Linux 接口 IPv4 地址/MAC 设置（ioctl；非 Linux 为占位实现）
internal/raw/            Linux AF_PACKET raw socket 封装（非 Linux 为占位实现）
internal/logging/        logrus 封装，日志自动附带 func 字段
webui/                   Vue3 + Vite + Element Plus 状态面板源码，dist 已提交仓库并通过 go:embed 嵌入
```

### 构建

要求：Go 1.27.5 或更高（见 `go.mod`）；运行环境为 Linux。仅重新构建前端时还需要 Node.js/npm。

```sh
# 运行测试
go test ./...

# 本地构建当前平台二进制（运行时仍需 Linux）
go build -o dist/iptv-proxy ./cmd/iptv-proxy

# Makefile 目标
make fmt          # gofmt -w .
make test         # go test ./...
make vet          # go vet ./...
make build        # 默认构建 linux/arm64 -> dist/iptv-proxy-linux-arm64
make build-amd64  # 构建 linux/amd64 -> dist/iptv-proxy-linux-amd64
make clean        # 删除 dist/

# 手动交叉编译（示例：注入 git describe 版本号）
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X main.version=$(git describe --tags --always 2>/dev/null || echo dev)" \
  -o dist/iptv-proxy ./cmd/iptv-proxy

# 修改前端后重新构建并嵌入二进制（需要 Node.js/npm）
# webui/dist 已提交仓库，仅构建 Go 二进制时不需要 Node.js
make web-build    # cd webui && npm ci && npm run build
make web-install  # 仅安装前端依赖
make web-dev      # Vite 开发服务器（0.0.0.0:5173），/status 的 HTTP/WS 代理到 http://127.0.0.1:4022
```

命令行参数与子命令：

```text
iptv-proxy [-c config.yaml] [--log-level trace|debug|info|warn|error]
iptv-proxy version
```

- `-c, --config`：YAML 配置文件路径；省略时仅使用环境变量与默认值。
- `--log-level`：覆盖配置中的 `log.level`。
- `version`：输出构建时注入的版本字符串（默认 `dev`；Makefile 注入 `git describe` 结果，Release 注入不带 `v` 前缀的 `X.Y.Z`）。

Docker 镜像使用仓库根目录 `Dockerfile` 多阶段构建：构建阶段基于 `golang:1.27-alpine`，运行阶段为 `scratch`，内嵌二进制与示例配置。默认 `ENTRYPOINT` 为 `/usr/local/bin/iptv-proxy`，默认 `CMD` 为 `-c /etc/iptv-proxy/config.yaml`（容器默认使用内置示例配置；挂载自定义配置时覆盖 CMD 或传入 `-c`）。`scratch` 镜像不包含 shell、包管理器和 CA 证书。

### 发布（GitHub Actions）

推送严格符合 `vX.Y.Z` 格式的 tag（如 `v0.0.4`）触发 `.github/workflows/release.yml`。workflow 监听 `v*.*.*`，但非严格数字格式会在校验阶段失败：

- 二进制矩阵：`linux/amd64`、`linux/arm64`。每个架构先运行 `go test ./...`，再生成 `iptv-proxy_<version>_linux_<arch>.tar.gz`（版本号不含 `v` 前缀），包内含 `iptv-proxy`、`config.example.yaml`、`README.md`、`LICENSE`。Release 同时上传 `SHA256SUMS`。
- 容器镜像矩阵：`linux/amd64`、`linux/arm64` 分别构建并以 digest 推送到 GHCR，随后合并为多架构 manifest：
  - `ghcr.io/<owner>/<repo>:vX.Y.Z`
  - `ghcr.io/<owner>/<repo>:X.Y.Z`
  - `ghcr.io/<owner>/<repo>:latest`（仅当该 tag 是仓库中最新的 `vX.Y.Z` 版本时更新）
- GitHub Release 自动生成发布说明；仅最新版本会被标记为 Latest。
- Release 完成后附带清理任务（`continue-on-error`）：删除仓库中失败和已取消的历史 workflow run（排除当前运行）。

### 配置

参考 `configs/config.example.yaml`。

#### 环境变量

**所有配置项都支持环境变量**，前缀为 `IPTV_PROXY_`，配置路径中的 `.` 替换为 `_` 并转为大写。优先级：`--log-level` > 环境变量 > 配置文件 > 默认值。只使用环境变量时可以不传 `-c/--config`。

| 环境变量 | 对应配置项 | 默认值 / 示例 |
|----------|------------|---------------|
| `IPTV_PROXY_LOG_LEVEL` | `log.level` | `info`（`trace`/`debug`/`info`/`warn`/`error`） |
| `IPTV_PROXY_AUTH_INTERFACE` | `auth.interface` | 空（默认使用 `multicast.interface`，如 `eth1`） |
| `IPTV_PROXY_AUTH_MAC` | `auth.mac` | 空（例：`02:00:00:00:00:01`） |
| `IPTV_PROXY_AUTH_MODE` | `auth.mode` | `dhcp`（`dhcp` / `static`） |
| `IPTV_PROXY_AUTH_STATIC_IP` | `auth.static_ip` | 空（例：`192.0.2.10/24` 或裸 IP） |
| `IPTV_PROXY_AUTH_STATIC_PREFIX` | `auth.static_prefix` | `24` |
| `IPTV_PROXY_AUTH_STATIC_APPLY` | `auth.static_apply` | `true` |
| `IPTV_PROXY_AUTH_DHCP_HOSTNAME` | `auth.dhcp.hostname` | `iptv-proxy` |
| `IPTV_PROXY_AUTH_DHCP_VENDOR_CLASS` | `auth.dhcp.vendor_class` | 空 |
| `IPTV_PROXY_AUTH_DHCP_RETRY_INTERVAL` | `auth.dhcp.retry_interval` | `5s` |
| `IPTV_PROXY_AUTH_DHCP_RELEASE_ON_EXIT` | `auth.dhcp.release_on_exit` | `false` |
| `IPTV_PROXY_MULTICAST_INTERFACE` | `multicast.interface` | 必填，如 `eth2` |
| `IPTV_PROXY_MULTICAST_SOURCE_MAC` | `multicast.source_mac` | 空（默认认证接口 MAC） |
| `IPTV_PROXY_MULTICAST_REPORT_INTERVAL` | `multicast.report_interval` | `30s` |
| `IPTV_PROXY_MULTICAST_LEAVE_DELAY` | `multicast.leave_delay` | `2s` |
| `IPTV_PROXY_MULTICAST_MAX_QUERY_DELAY` | `multicast.max_query_delay` | `5s` |
| `IPTV_PROXY_MULTICAST_SEND_LEAVE` | `multicast.send_leave` | `true` |
| `IPTV_PROXY_MULTICAST_REPORT_MODE` | `multicast.report_mode` | `both`（`multicast` 仅组播接口 / `auth` 仅认证接口 / `both` 两个接口都发） |
| `IPTV_PROXY_MULTICAST_BUFFER_SIZE` | `multicast.buffer_size` | `256` |
| `IPTV_PROXY_MULTICAST_READ_BUFFER_BYTES` | `multicast.read_buffer_bytes` | `4194304` |
| `IPTV_PROXY_HTTP_LISTEN` | `http.listen` | `0.0.0.0:4022` |
| `IPTV_PROXY_HTTP_CONTENT_TYPE` | `http.content_type` | `video/mpeg` |
| `IPTV_PROXY_HTTP_MAX_CLIENTS` | `http.max_clients` | `32` |
| `IPTV_PROXY_HTTP_ENABLE_STATUS` | `http.enable_status` | `true` |
| `IPTV_PROXY_HTTP_STATUS_INTERVAL` | `http.status_interval` | `1s` |

布尔值使用 `true`/`false`（或 `1`/`0`），时长使用 Go duration 格式（如 `30s`、`250ms`、`2m`）。示例（不挂载配置文件）：

```sh
IPTV_PROXY_AUTH_INTERFACE=eth1 \
IPTV_PROXY_AUTH_MODE=dhcp \
IPTV_PROXY_MULTICAST_INTERFACE=eth2 \
IPTV_PROXY_HTTP_LISTEN=192.0.2.10:80 \
IPTV_PROXY_HTTP_STATUS_INTERVAL=1s \
./iptv-proxy
```

#### 认证接口（`auth`）

- `auth.interface`：认证接口名（容器内看到的网卡名）。可选；未设置时回退到 `multicast.interface`。
- `auth.mode`：
  - `dhcp`：在认证接口上打开 AF_PACKET raw socket（`ETH_P_IP`、非混杂），以 UDP 端口 68 收发 DHCP，接口无 IP 也可工作。
    - DISCOVER 以及 REQUEST（选择/重绑定）设置广播标志；携带 Option 61（类型 1 + MAC）、参数请求列表（子网掩码、路由器、DNS、域名、租期、T1、T2）、Hostname 与可选的 Vendor Class，以及 Max Message Size 1500。
    - 处理 OFFER/ACK/NAK；忽略 XID 或 CHADDR 不匹配的应答。收不到响应时按 `auth.dhcp.retry_interval` 重传，收到 NAK 会重新开始获取流程。
    - 在 T1 向服务器地址续租、在 T2 改为广播重绑定（优先使用服务器下发的 T1/T2，否则默认为租期的 1/2 与 7/8）；租约丢失/过期时清空租约状态、尝试清除认证接口 IPv4 地址并重新获取。
    - 获得租约后（初始化与续租）通过 ioctl 配置认证接口的 IPv4 地址与掩码；失败仅告警并继续，原始报文仍使用租约 IP。租约 IP 同时作为 IGMP 源 IP。
    - `auth.dhcp.release_on_exit` 为 `true` 时，退出前尽力发送 DHCPRELEASE。
  - `static`：使用 `auth.static_ip` 作为 IGMP 源 IP 与状态中的 `lease_ip`。
    - `auth.static_ip` 支持 CIDR（如 `192.0.2.10/24`），或写裸 IPv4 并配合 `auth.static_prefix`（默认 24；带 CIDR 时忽略 `static_prefix`）；仅支持 IPv4。
    - `auth.static_apply`（默认 `true`）为 `true` 时通过 ioctl 给认证接口设置该地址/掩码；失败仅告警并继续。
- `auth.mac`：可选。启动时通过 ioctl 设置认证接口 MAC；成功后 DHCP 客户端与 IGMP 默认源 MAC 均使用该 MAC。设置失败仅告警并沿用接口当前 MAC。
- `auth.dhcp.hostname` / `auth.dhcp.vendor_class`：DHCP Option 12 / 60，为空时不发送。
- `auth.dhcp.retry_interval`：DHCP 重传/等待间隔，必须大于 0，默认 `5s`。
- `auth.dhcp.release_on_exit`：退出时是否发送 DHCPRELEASE，默认 `false`。

#### 组播接口（`multicast`）

- `multicast.interface`：必填，组播接口名。程序在其上打开 AF_PACKET `SOCK_RAW` 套接字（`ETH_P_ALL`，尝试加入混杂模式；加入失败不视为致命错误），自行构造/解析 Ethernet、IPv4、IGMP 与 UDP 帧；内核接口无需配置 IP。
- `multicast.source_mac`：IGMP 帧源 MAC；默认使用认证接口 MAC（若配置了 `auth.mac` 且设置成功则为其值）。如果 OLT 同时校验 IGMP 源 MAC 与 DHCP 租约 MAC，请保证二者一致。
- `multicast.report_interval`：活动组周期重发 IGMPv2 Report 的间隔，必须大于 0，默认 `30s`。
- `multicast.leave_delay`：最后一个订阅者离开后延迟发送 Leave 的时间，默认 `2s`；延迟内重新加入会取消 Leave；设为 `0` 立即发送。
- `multicast.max_query_delay`：响应 IGMP Query 的随机延迟上限，默认 `5s`；实际延迟上限为 `min(Query 的 Max Resp Time, max_query_delay)`，设为 `0` 表示不限制（完全按 Query 自带的 Max Resp Time）。
- `multicast.send_leave`：最后订阅者离开时是否发送 IGMPv2 Leave，默认 `true`；为 `false` 时只清理本地成员状态。
- `multicast.report_mode`（默认 `both`）：IGMPv2 Report/Leave 的发送接口模式。
  - `multicast`：仅在组播接口发送；
  - `auth`：仅在认证接口发送（若认证接口是独立接口，则为其打开 `ETH_P_IP`、非混杂 raw socket）；
  - `both`：组播接口与认证接口都发送；当认证接口与组播接口相同（或未设置 `auth.interface` 导致回退）时自动去重，仅发送一次。

  旧配置项 `multicast.report_on_auth` 已移除（`false` 对应 `multicast`，`true` 对应 `both`）。
- `multicast.buffer_size`：每个 HTTP 订阅者的包缓冲队列长度，最小 8，默认 `256`；队列满时丢弃该订阅者最旧的包并累加 `dropped`。
- `multicast.read_buffer_bytes`：组播 raw socket 的 `SO_RCVBUF` 值，默认 `4194304`（4 MiB）；必须 >= 0，`0` 表示使用系统默认值。

组播行为：

- 会话按 `(group, port)` 区分；IGMP 组成员关系对组做引用计数，同一组的多个端口会话共享成员关系，最后一个会话离开后触发 Leave 流程。
- 第一个 HTTP 订阅者加入某个 `(group, port)` 会话时，立即发送 IGMPv2 Membership Report（目的地址为组播组地址）；同一会话的后续订阅者复用订阅。IGMP 源 IP 尚未就绪时（例如 DHCP 尚未拿到租约）会暂缓发送，源 IP 就绪后自动为所有活动组补发 Report。
- 只处理 IGMP Query 报文：支持 8 字节的 IGMPv1/v2 Query（General 与 Group-Specific）以及 IGMPv3 Query 的基本字段解析（v3 Query 按组地址匹配，源列表不参与匹配）；其他 IGMP 类型忽略。响应始终为 IGMPv2 Report。General Query（组地址为 `0.0.0.0`）会为所有活动组回复，Group-Specific Query 只为匹配组回复；随机延迟在 `[0, 上限]` 内，到期时若该组仍处于活动成员状态才发送。
- IGMP 源 IP 变化时（例如 DHCP 续租/重绑定得到新地址），会立即为所有活动组重发 Report。
- Report 发送到组播组地址，Leave 发送到 `224.0.0.2`；IGMP 帧为不带 VLAN 标签的 Ethernet II 帧，IPv4 头带 TTL=1、TOS=0xc0 与 Router Alert 选项（`0x94 0x04 0x0000`）。
- 入站帧解析支持最多 4 层 VLAN 标签（`0x8100` / `0x88a8` / `0x9100`），解析时剥除标签；因此带 VLAN 标签的 IGMP Query 与组播 UDP 帧同样可以被处理，标签层数超限或帧非法时丢弃。
- UDP 分发路径中，收到的 IPv4 组播 UDP 报文按 `(目的组地址, 目的端口)` 分发给对应订阅者；非组播目的地址或分片的 IPv4 报文会被丢弃，其他协议不处理。

#### HTTP（`http`）

- `http.listen`：监听地址，默认 `0.0.0.0:4022`；主机部分必须是 IP 地址或留空（如 `:4022`），端口范围 1–65535。
- `http.content_type`：流响应 `Content-Type`，默认 `video/mpeg`，不能为空。
- `http.max_clients`：最大并发 HTTP 订阅数，默认 `32`；`0` 表示不限制；达到上限后新订阅返回 503。
- `http.enable_status`：是否启用 `/status` 页面与 WebSocket 推送，默认 `true`；关闭时 `/status` 返回 404，`/` 返回纯文本说明。
- `http.status_interval`：WebSocket 状态快照主动推送间隔，必须大于 0，默认 `1s`。

接口：

- `GET /udp/<multicast-ip>:<port>`：udpxy 风格组播流转 HTTP。目标必须是 IPv4 组播地址且端口为 1–65535，否则返回 400；非 GET 返回 405。订阅失败（含超过最大客户端数）返回 503。响应为流式输出（无 `Content-Length`），设置配置的 `Content-Type` 以及 `Cache-Control: no-cache`、`Pragma: no-cache`、`Connection: close`，并将 UDP 负载原样作为响应体。
- `GET /rtp/<multicast-ip>:<port>`：与 `/udp/` 完全相同的别名，不会剥离 RTP 头。
- `/status`（普通 HTTP 请求，GET/HEAD）：返回内嵌的 Vue3 实时监控页面；其他方法返回 405。
- `/status`（WebSocket Upgrade）：请求无 `Origin` 头或与请求 Host 同源时允许升级；连接建立后立即推送一次快照，之后每隔 `http.status_interval` 推送一次。JSON 字段：`version`、`uptime`、`uptime_seconds`、`time`（UTC RFC3339）、`lease_ip`、`clients`、`sessions[]`（每项含 `group`、`port`、`clients`、`packets`、`bytes`、`dropped`）、`totals`（`sessions`、`packets`、`bytes`、`dropped`）。`lease_ip` 为当前 DHCP 租约 IP 或静态 IP，未就绪时为空字符串。
- `/`：启用状态面板且为 GET/HEAD 时返回监控页面，否则返回纯文本说明。
- `/healthz`：返回纯文本 `ok`（不限制请求方法）。
- `/assets/...`：内嵌前端静态资源。

示例：

```sh
# 浏览器打开实时状态面板
open http://127.0.0.1:4022/status

# 使用任意 WebSocket 客户端观察推送
websocat ws://127.0.0.1:4022/status

# 播放组播流
ffplay http://127.0.0.1:4022/udp/233.252.0.1:5000

# 健康检查
curl http://127.0.0.1:4022/healthz
```

#### 配置校验

加载配置时会返回以下校验错误：

- `auth.mode` 必须为 `dhcp` 或 `static`；`auth.mac`、`multicast.source_mac` 若非空必须为合法 MAC。
- `dhcp` 模式要求 `auth.dhcp.retry_interval > 0`；`static` 模式要求 `auth.static_ip` 为合法 IPv4（支持 CIDR），裸 IP 时 `auth.static_prefix` 为 0–32。
- `multicast.interface` 必填；`multicast.report_interval > 0`；`leave_delay >= 0`；`max_query_delay >= 0`；`buffer_size >= 8`；`read_buffer_bytes >= 0`；`report_mode` 为 `multicast`/`auth`/`both` 之一。
- `http.listen` 必须为有效的 `host:port`（host 为空或 IP 字面量，端口 1–65535）；`http.content_type` 不能为空；`http.max_clients >= 0`；`http.status_interval > 0`；`log.level` 不能为空（启动时还会解析为合法日志级别）。

### 日志与退出行为

- 日志基于 logrus（文本格式、RFC3339 时间戳），级别：`trace`、`debug`、`info`、`warn`、`error`；程序日志自动附带 `func` 字段，值为形如 `internal.dhcp.Client.Run` 的调用路径。
- `trace` 级别下会额外记录每个 HTTP 流请求的 `remote`、方法、URL、协议、请求头、`Content-Length`，响应头与状态码，以及首个响应数据块的长度和最多 32 字节的十六进制前缀。
- 收到 `SIGINT`/`SIGTERM` 或任一组件返回错误时触发优雅退出：停止 HTTP 服务（最多等待 5s）并关闭 raw socket；若 `auth.dhcp.release_on_exit=true`，退出前会尽力发送 DHCPRELEASE。任一组件出错时进程以非零状态退出。

### 容器部署建议

典型拓扑：PON Stick / 光猫透传口 -> 交换机 trunk -> 运行容器的主机或路由器。在宿主机上为认证 VLAN、组播 VLAN 分别创建独立二层网络（bridge），不要把两个 VLAN 放进同一个 bridge 广播域。

1. 创建三个独立 bridge（示例名）：
   - `br-auth`：认证 VLAN 接口 + `veth-auth`
   - `br-mc`：组播 VLAN 接口 + `veth-mc`
   - `br-lan`：LAN 接口 + `veth-lan`
2. 创建三个 veth 对（`veth-lan`、`veth-auth`、`veth-mc`），并在容器配置中依次挂载。容器内实际网卡名以 `ip link` 为准，对应填入 `auth.interface` / `multicast.interface`，`http.listen` 绑定 LAN 地址。
3. 三个 bridge 二层隔离后，组播流量只会进入组播接口由程序处理，不会泛洪到认证 VLAN；无需 bridge filter 或 IGMP snooping 作为隔离手段。
4. 权限：容器需要 `CAP_NET_RAW` 以创建 AF_PACKET raw socket（组播接口、DHCP 传输、认证接口 Report 发送都需要）；如需通过 ioctl 设置接口 IPv4/MAC（DHCP 后配置地址、`static_apply`、`auth.mac`），还需要 `CAP_NET_ADMIN`。缺少 `CAP_NET_ADMIN` 时相关操作只记录告警并继续，但 `auth.mac` 或静态地址不会生效。可使用 `--cap-add NET_RAW --cap-add NET_ADMIN` 或 `--privileged`。
5. 如果运营商设备绑定 DHCP 租约 MAC，可在认证接口设置固定 MAC（如 `02:00:00:00:00:01`）；同时避免宿主机与容器内同时运行 DHCP 客户端争抢同一个租约。

示例配置（容器内三网卡）：

```yaml
auth:
  interface: eth1
  mode: dhcp
multicast:
  interface: eth2
http:
  listen: 192.0.2.10:80
  enable_status: true
```

静态认证示例（认证接口不跑 DHCP，固定 IP 作为 IGMP 源）：

```yaml
auth:
  interface: eth1
  mode: static
  static_ip: 192.0.2.10/24
  static_apply: false
```

### 测试

```sh
go test ./...
```

测试覆盖：Ethernet/VLAN/IPv4/UDP/IGMP 报文编解码与校验和（含 Router Alert/TOS）；DHCP 报文与租约解析、获取/续租/释放、重传、NAK 后重新获取；IGMP 加入/离开/延迟离开/重新加入取消离开/Query 响应/源 IP 更新/多 Report 接口（含仅认证接口）；组播会话 fan-out、慢客户端丢最旧包、同组不同端口、订阅参数校验；HTTP 流式转发、`/rtp/` 别名、非法目标、客户端上限、嵌入前端资源、`/healthz`、WebSocket 主动推送与禁用状态面板；配置文件/环境变量（含仅环境变量、环境变量覆盖文件、示例配置加载）、认证接口回退、Report 接口计算与配置校验；日志 `func` 字段格式。

### 许可证

本项目基于 [MIT License](LICENSE) 开源。

实际链接进 Go 二进制的模块及其许可证（均为宽松或弱 copyleft，不含 GPL/AGPL/LGPL/SSPL）：

| 依赖 | 许可证 |
|------|--------|
| `github.com/spf13/cobra`、`github.com/spf13/afero`、`github.com/inconshreveable/mousetrap` | Apache-2.0 |
| `go.yaml.in/yaml/v3` | MIT / Apache-2.0（双许可） |
| `github.com/spf13/viper`、`github.com/spf13/cast`、`github.com/sirupsen/logrus`、`github.com/go-viper/mapstructure/v2`、`github.com/pelletier/go-toml/v2`、`github.com/sagikazarmark/locafero`、`github.com/sourcegraph/conc`、`github.com/subosito/gotenv` | MIT |
| `github.com/fsnotify/fsnotify`、`github.com/spf13/pflag`、`golang.org/x/sys`、`golang.org/x/text` | BSD-3-Clause |
| `github.com/gorilla/websocket` | BSD-2-Clause |

前端状态面板的直接依赖：`vue`、`element-plus`、`vite`、`@vitejs/plugin-vue` 为 MIT；`lightningcss` 为 MPL-2.0（Vite 构建期 CSS 处理依赖，不作为独立工具随二进制发布）。前端完整依赖及许可见 `webui/package-lock.json`。

最终二进制实际链接的 Go 模块可通过以下命令核查：

```sh
GOOS=linux GOARCH=amd64 go list -deps \
  -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' \
  ./cmd/iptv-proxy | sort -u
```

<a id="en"></a>

## English

An IPTV multicast-to-HTTP proxy designed for deployments where the authentication interface and the multicast interface are separated. On Linux, it uses AF_PACKET raw sockets to send and receive DHCP, IGMP and multicast Ethernet frames directly: the auth interface obtains a DHCP lease or uses a static IP as the IGMP source address, the multicast interface handles IGMP and multicast traffic, and the HTTP side manages IGMP memberships on demand and fans multicast UDP payloads out to multiple clients.

### Features

- **Separate auth and multicast interfaces**: `auth.mode` supports `dhcp` and `static`. DHCP is exchanged over AF_PACKET broadcasts (works even when the interface has no IP), while `static` uses the configured IPv4 address directly. The multicast interface uses an AF_PACKET raw socket (`ETH_P_ALL`, attempts to join promiscuous mode) to send and receive frames and needs no IP configuration.
- **Configurable IGMP report interfaces**: IGMPv2 Membership Report / Leave uses the auth interface lease IP (or static IP) as source IP, with a configurable source MAC. `multicast.report_mode` can send only on the multicast interface, only on the auth interface, or on both; duplicate interfaces are deduplicated automatically, which fits OLT/BNG deployments that listen for IGMP on the auth VLAN. IGMP frames carry TTL=1, TOS=0xc0 and the Router Alert IP option.
- **udpxy-compatible HTTP API**: `/udp/<multicast-ip>:<port>` and `/rtp/<multicast-ip>:<port>` (identical behavior; the RTP header is not stripped). Multiple clients of the same `(group, port)` share one subscription; when a slow client's buffer is full, the oldest payload is dropped; a maximum client limit is supported.
- **Real-time status dashboard**: `/status` is both an embedded Vue3 + Element Plus page and a WebSocket endpoint. The server pushes JSON snapshots every `http.status_interval`, showing the lease/static IP, client count, active sessions and statistics. The frontend build artifacts are embedded into the binary via `go:embed`.
- **Container friendly**: connect the auth, multicast and LAN networks as three independent L2 networks; there is no need to bridge different VLANs into one broadcast domain or to use bridge filters to prevent cross-VLAN flooding.
- **Single static binary**: written in pure Go with no cgo. **Runs on Linux only** (requires AF_PACKET and ioctl); non-Linux platforms only provide stubs returning unsupported errors.

### Repository layout

```text
cmd/iptv-proxy/          CLI entry point (cobra: -c/--config, --log-level, version subcommand)
internal/app/            Component wiring, signal handling and graceful shutdown
internal/config/         Configuration loading (viper) and validation
internal/dhcp/           DHCPv4 client (DISCOVER/OFFER/REQUEST/ACK/RENEW/REBIND/RELEASE) and Linux AF_PACKET transport
internal/igmp/           IGMPv2 group membership, Query responses, multicast UDP dispatch
internal/packet/         Ethernet/VLAN/IPv4/UDP/IGMP encoding/decoding and checksums
internal/proxy/          Multicast sessions and subscriber management (fan-out, slow-client drops, client limit)
internal/server/         HTTP server (udpxy-compatible endpoints, /status, /healthz, WebSocket push)
internal/netio/          Linux interface IPv4 address/MAC configuration (ioctl; stubs on non-Linux)
internal/raw/            Linux AF_PACKET raw socket wrapper (stubs on non-Linux)
internal/logging/        logrus wrapper; logs automatically include a func field
webui/                   Vue3 + Vite + Element Plus dashboard source; dist is committed and embedded via go:embed
```

### Build

Requirements: Go 1.27.5 or newer (see `go.mod`); runtime environment is Linux. Node.js/npm is only needed when rebuilding the frontend.

```sh
# Run tests
go test ./...

# Build a binary for the current platform (still requires Linux at runtime)
go build -o dist/iptv-proxy ./cmd/iptv-proxy

# Makefile targets
make fmt          # gofmt -w .
make test         # go test ./...
make vet          # go vet ./...
make build        # builds linux/arm64 by default -> dist/iptv-proxy-linux-arm64
make build-amd64  # builds linux/amd64 -> dist/iptv-proxy-linux-amd64
make clean        # remove dist/

# Manual cross-compilation (example: inject git describe version)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X main.version=$(git describe --tags --always 2>/dev/null || echo dev)" \
  -o dist/iptv-proxy ./cmd/iptv-proxy

# Rebuild and embed the frontend after modifying it (requires Node.js/npm)
# webui/dist is committed to the repository; Node.js is not needed for Go-only builds
make web-build    # cd webui && npm ci && npm run build
make web-install  # install frontend dependencies only
make web-dev      # Vite dev server (0.0.0.0:5173), proxies /status HTTP/WS to http://127.0.0.1:4022
```

CLI flags and subcommands:

```text
iptv-proxy [-c config.yaml] [--log-level trace|debug|info|warn|error]
iptv-proxy version
```

- `-c, --config`: path to the YAML configuration file; when omitted, only environment variables and defaults are used.
- `--log-level`: overrides `log.level` from configuration.
- `version`: prints the version string injected at build time (defaults to `dev`; the Makefile injects the `git describe` result and releases inject `X.Y.Z` without the `v` prefix).

The Docker image is built with the multi-stage `Dockerfile` at the repository root: the build stage uses `golang:1.27-alpine`, and the runtime stage is `scratch` with the embedded binary and example configuration. The default `ENTRYPOINT` is `/usr/local/bin/iptv-proxy` and the default `CMD` is `-c /etc/iptv-proxy/config.yaml` (the container uses the built-in example configuration by default; override CMD or pass `-c` when mounting a custom configuration). The `scratch` image contains no shell, package manager or CA certificates.

### Release (GitHub Actions)

Pushing a tag strictly matching `vX.Y.Z` (e.g. `v0.0.4`) triggers `.github/workflows/release.yml`. The workflow listens for `v*.*.*`, but non-strict numeric formats fail during validation:

- Binary matrix: `linux/amd64` and `linux/arm64`. Each architecture first runs `go test ./...`, then produces `iptv-proxy_<version>_linux_<arch>.tar.gz` (version without the `v` prefix), containing `iptv-proxy`, `config.example.yaml`, `README.md` and `LICENSE`. The release also uploads `SHA256SUMS`.
- Container image matrix: `linux/amd64` and `linux/arm64` are built and pushed to GHCR by digest, then merged into a multi-arch manifest:
  - `ghcr.io/<owner>/<repo>:vX.Y.Z`
  - `ghcr.io/<owner>/<repo>:X.Y.Z`
  - `ghcr.io/<owner>/<repo>:latest` (updated only when the tag is the newest `vX.Y.Z` release in the repository)
- GitHub Release notes are generated automatically; only the newest version is marked as Latest.
- A cleanup job (`continue-on-error`) runs after the release: it deletes failed and cancelled historical workflow runs in the repository (excluding the current run).

### Configuration

See `configs/config.example.yaml`.

#### Environment variables

**Every configuration key supports environment variables**, with the prefix `IPTV_PROXY_`; dots in configuration paths are replaced with `_` and converted to uppercase. Precedence: `--log-level` > environment variables > configuration file > defaults. When using only environment variables, `-c/--config` may be omitted.

| Environment variable | Configuration key | Default / example |
|----------------------|-------------------|-------------------|
| `IPTV_PROXY_LOG_LEVEL` | `log.level` | `info` (`trace`/`debug`/`info`/`warn`/`error`) |
| `IPTV_PROXY_AUTH_INTERFACE` | `auth.interface` | empty (defaults to `multicast.interface`, e.g. `eth1`) |
| `IPTV_PROXY_AUTH_MAC` | `auth.mac` | empty (e.g. `02:00:00:00:00:01`) |
| `IPTV_PROXY_AUTH_MODE` | `auth.mode` | `dhcp` (`dhcp` / `static`) |
| `IPTV_PROXY_AUTH_STATIC_IP` | `auth.static_ip` | empty (e.g. `192.0.2.10/24` or bare IP) |
| `IPTV_PROXY_AUTH_STATIC_PREFIX` | `auth.static_prefix` | `24` |
| `IPTV_PROXY_AUTH_STATIC_APPLY` | `auth.static_apply` | `true` |
| `IPTV_PROXY_AUTH_DHCP_HOSTNAME` | `auth.dhcp.hostname` | `iptv-proxy` |
| `IPTV_PROXY_AUTH_DHCP_VENDOR_CLASS` | `auth.dhcp.vendor_class` | empty |
| `IPTV_PROXY_AUTH_DHCP_RETRY_INTERVAL` | `auth.dhcp.retry_interval` | `5s` |
| `IPTV_PROXY_AUTH_DHCP_RELEASE_ON_EXIT` | `auth.dhcp.release_on_exit` | `false` |
| `IPTV_PROXY_MULTICAST_INTERFACE` | `multicast.interface` | required, e.g. `eth2` |
| `IPTV_PROXY_MULTICAST_SOURCE_MAC` | `multicast.source_mac` | empty (defaults to auth interface MAC) |
| `IPTV_PROXY_MULTICAST_REPORT_INTERVAL` | `multicast.report_interval` | `30s` |
| `IPTV_PROXY_MULTICAST_LEAVE_DELAY` | `multicast.leave_delay` | `2s` |
| `IPTV_PROXY_MULTICAST_MAX_QUERY_DELAY` | `multicast.max_query_delay` | `5s` |
| `IPTV_PROXY_MULTICAST_SEND_LEAVE` | `multicast.send_leave` | `true` |
| `IPTV_PROXY_MULTICAST_REPORT_MODE` | `multicast.report_mode` | `both` (`multicast` multicast interface only / `auth` auth interface only / `both` both interfaces) |
| `IPTV_PROXY_MULTICAST_BUFFER_SIZE` | `multicast.buffer_size` | `256` |
| `IPTV_PROXY_MULTICAST_READ_BUFFER_BYTES` | `multicast.read_buffer_bytes` | `4194304` |
| `IPTV_PROXY_HTTP_LISTEN` | `http.listen` | `0.0.0.0:4022` |
| `IPTV_PROXY_HTTP_CONTENT_TYPE` | `http.content_type` | `video/mpeg` |
| `IPTV_PROXY_HTTP_MAX_CLIENTS` | `http.max_clients` | `32` |
| `IPTV_PROXY_HTTP_ENABLE_STATUS` | `http.enable_status` | `true` |
| `IPTV_PROXY_HTTP_STATUS_INTERVAL` | `http.status_interval` | `1s` |

Booleans use `true`/`false` (or `1`/`0`), and durations use Go duration syntax (e.g. `30s`, `250ms`, `2m`). Example (without a configuration file):

```sh
IPTV_PROXY_AUTH_INTERFACE=eth1 \
IPTV_PROXY_AUTH_MODE=dhcp \
IPTV_PROXY_MULTICAST_INTERFACE=eth2 \
IPTV_PROXY_HTTP_LISTEN=192.0.2.10:80 \
IPTV_PROXY_HTTP_STATUS_INTERVAL=1s \
./iptv-proxy
```

#### Auth interface (`auth`)

- `auth.interface`: auth interface name (the NIC name as seen inside the container). Optional; falls back to `multicast.interface` when unset.
- `auth.mode`:
  - `dhcp`: opens an AF_PACKET raw socket on the auth interface (`ETH_P_IP`, non-promiscuous) and exchanges DHCP over UDP port 68; works even when the interface has no IP.
    - DISCOVER and REQUEST (selecting/rebinding) set the broadcast flag; messages carry Option 61 (type 1 + MAC), a parameter request list (subnet mask, router, DNS, domain name, lease time, T1, T2), Hostname, optional Vendor Class, and Max Message Size 1500.
    - Handles OFFER/ACK/NAK; ignores replies whose XID or CHADDR does not match. Retransmits every `auth.dhcp.retry_interval` when no reply arrives; receiving NAK restarts the acquisition process.
    - Renews from the server address at T1 and switches to broadcast rebinding at T2 (server-provided T1/T2 take precedence; otherwise defaults are 1/2 and 7/8 of the lease time). On lease loss/expiry, clears the lease state, attempts to clear the auth interface IPv4 address and reacquires.
    - After obtaining a lease (both initial acquisition and renewal), configures the auth interface IPv4 address and netmask via ioctl; failures only log a warning and processing continues, and raw frames still use the lease IP. The lease IP is also used as the IGMP source IP.
    - When `auth.dhcp.release_on_exit` is `true`, makes a best-effort DHCPRELEASE on exit.
  - `static`: uses `auth.static_ip` as the IGMP source IP and the `lease_ip` reported in status.
    - `auth.static_ip` accepts CIDR notation (e.g. `192.0.2.10/24`), or a bare IPv4 address combined with `auth.static_prefix` (default 24; `static_prefix` is ignored when CIDR is given). IPv4 only.
    - When `auth.static_apply` (default `true`) is `true`, configures that address/netmask on the auth interface via ioctl; failures only log a warning and continue.
- `auth.mac`: optional. Sets the auth interface MAC via ioctl at startup; on success, both the DHCP client and the default IGMP source MAC use it. On failure, only a warning is logged and the current interface MAC is kept.
- `auth.dhcp.hostname` / `auth.dhcp.vendor_class`: DHCP Option 12 / 60; not sent when empty.
- `auth.dhcp.retry_interval`: DHCP retransmission/wait interval, must be greater than 0, default `5s`.
- `auth.dhcp.release_on_exit`: whether to send DHCPRELEASE on exit, default `false`.

#### Multicast interface (`multicast`)

- `multicast.interface`: required, multicast interface name. The program opens an AF_PACKET `SOCK_RAW` socket on it (`ETH_P_ALL`, attempts to join promiscuous mode; failure to join is not fatal) and constructs/parses Ethernet, IPv4, IGMP and UDP frames itself; the kernel interface needs no IP configuration.
- `multicast.source_mac`: source MAC of IGMP frames; defaults to the auth interface MAC (or the value of `auth.mac` if configured and applied successfully). If the OLT validates both the IGMP source MAC and the DHCP lease MAC, keep them consistent.
- `multicast.report_interval`: interval for periodically resending IGMPv2 Reports for active groups, must be greater than 0, default `30s`.
- `multicast.leave_delay`: delay before sending Leave after the last subscriber leaves, default `2s`; rejoining within the delay cancels the Leave; `0` sends immediately.
- `multicast.max_query_delay`: upper bound for the random delay when responding to IGMP Query, default `5s`. The effective upper bound is `min(Query Max Resp Time, max_query_delay)`; `0` means no limit (use the Query's own Max Resp Time).
- `multicast.send_leave`: whether to send an IGMPv2 Leave when the last subscriber leaves, default `true`; when `false`, only local membership state is cleaned up.
- `multicast.report_mode` (default `both`): interface mode for sending IGMPv2 Report/Leave.
  - `multicast`: send only on the multicast interface;
  - `auth`: send only on the auth interface (if the auth interface is a separate interface, an `ETH_P_IP`, non-promiscuous raw socket is opened for it);
  - `both`: send on both the multicast and auth interfaces; when the auth interface and multicast interface are the same (or `auth.interface` is unset and falls back), duplicates are removed and frames are sent only once.

  The legacy `multicast.report_on_auth` key has been removed (`false` corresponds to `multicast`, `true` to `both`).
- `multicast.buffer_size`: per-subscriber HTTP payload queue length, minimum 8, default `256`; when full, the oldest payload for that subscriber is dropped and `dropped` is incremented.
- `multicast.read_buffer_bytes`: `SO_RCVBUF` value for the multicast raw socket, default `4194304` (4 MiB); must be >= 0, and `0` keeps the system default.

Multicast behavior:

- Sessions are keyed by `(group, port)`; IGMP group membership is reference-counted per group, so multiple port sessions for the same group share membership, and the Leave flow is triggered when the last session leaves.
- When the first HTTP subscriber joins a `(group, port)` session, an IGMPv2 Membership Report is sent immediately (destination: the multicast group address); subsequent subscribers of the same session reuse the subscription. If the IGMP source IP is not ready yet (e.g. DHCP has not obtained a lease), the report is deferred and automatically sent for all active groups once the source IP is ready.
- Only IGMP Query messages are handled: 8-byte IGMPv1/v2 Queries (General and Group-Specific) and basic IGMPv3 Query fields are parsed (v3 Queries match by group address; the source list is not used for matching); other IGMP types are ignored. Responses are always IGMPv2 Reports. General Queries (group address `0.0.0.0`) are answered for all active groups, Group-Specific Queries only for the matching group; the random delay is in `[0, upper bound]`, and a Report is sent only if the group is still an active member when the timer expires.
- When the IGMP source IP changes (e.g. a DHCP renewal/rebind obtains a new address), Reports are immediately resent for all active groups.
- Reports are sent to the multicast group address and Leaves are sent to `224.0.0.2`; IGMP frames are untagged Ethernet II frames whose IPv4 header carries TTL=1, TOS=0xc0 and the Router Alert option (`0x94 0x04 0x0000`).
- Inbound frame parsing supports up to 4 VLAN tags (`0x8100` / `0x88a8` / `0x9100`), which are stripped during parsing; therefore VLAN-tagged IGMP Queries and multicast UDP frames are handled too. Frames with too many tags or malformed frames are dropped.
- On the UDP dispatch path, received IPv4 multicast UDP datagrams are dispatched to subscribers by `(destination group address, destination port)`; IPv4 packets with non-multicast destination addresses or fragmented packets are dropped, and other protocols are ignored.

#### HTTP (`http`)

- `http.listen`: listen address, default `0.0.0.0:4022`; the host part must be an IP address or empty (e.g. `:4022`), port range 1–65535.
- `http.content_type`: streaming response `Content-Type`, default `video/mpeg`, must not be empty.
- `http.max_clients`: maximum concurrent HTTP subscriptions, default `32`; `0` means unlimited; new subscriptions return 503 once the limit is reached.
- `http.enable_status`: enable the `/status` page and WebSocket push, default `true`; when disabled, `/status` returns 404 and `/` returns plain text.
- `http.status_interval`: WebSocket status snapshot push interval, must be greater than 0, default `1s`.

Endpoints:

- `GET /udp/<multicast-ip>:<port>`: udpxy-style multicast-to-HTTP streaming. The target must be an IPv4 multicast address with a port in 1–65535, otherwise 400 is returned; non-GET requests return 405. Subscription failures (including exceeding the client limit) return 503. The response is streamed (no `Content-Length`), with the configured `Content-Type` plus `Cache-Control: no-cache`, `Pragma: no-cache` and `Connection: close`; the UDP payload is written to the response body unchanged.
- `GET /rtp/<multicast-ip>:<port>`: exact alias of `/udp/`; does not strip the RTP header.
- `/status` (plain HTTP request, GET/HEAD): returns the embedded Vue3 real-time dashboard; other methods return 405.
- `/status` (WebSocket Upgrade): allowed when the request has no `Origin` header or `Origin` matches the request Host; an initial snapshot is pushed immediately after connect, then one every `http.status_interval`. JSON fields: `version`, `uptime`, `uptime_seconds`, `time` (UTC RFC3339), `lease_ip`, `clients`, `sessions[]` (each with `group`, `port`, `clients`, `packets`, `bytes`, `dropped`), `totals` (`sessions`, `packets`, `bytes`, `dropped`). `lease_ip` is the current DHCP lease IP or static IP, or an empty string when not ready.
- `/`: returns the dashboard for GET/HEAD when the status dashboard is enabled; otherwise returns plain text.
- `/healthz`: returns plain text `ok` (any HTTP method).
- `/assets/...`: embedded frontend static assets.

Examples:

```sh
# Open the real-time status dashboard in a browser
open http://127.0.0.1:4022/status

# Observe pushes with any WebSocket client
websocat ws://127.0.0.1:4022/status

# Play a multicast stream
ffplay http://127.0.0.1:4022/udp/233.252.0.1:5000

# Health check
curl http://127.0.0.1:4022/healthz
```

#### Configuration validation

Loading configuration rejects the following:

- `auth.mode` must be `dhcp` or `static`; `auth.mac` and `multicast.source_mac` must be valid MAC addresses when non-empty.
- `dhcp` mode requires `auth.dhcp.retry_interval > 0`; `static` mode requires `auth.static_ip` to be a valid IPv4 address (CIDR supported), and `auth.static_prefix` must be 0–32 for a bare IP.
- `multicast.interface` is required; `multicast.report_interval > 0`; `leave_delay >= 0`; `max_query_delay >= 0`; `buffer_size >= 8`; `read_buffer_bytes >= 0`; `report_mode` must be one of `multicast`/`auth`/`both`.
- `http.listen` must be a valid `host:port` (host empty or an IP literal, port 1–65535); `http.content_type` must not be empty; `http.max_clients >= 0`; `http.status_interval > 0`; `log.level` must not be empty (it is also parsed as a valid log level at startup).

### Logging and shutdown behavior

- Logging is based on logrus (text format, RFC3339 timestamps), with levels `trace`, `debug`, `info`, `warn` and `error`. Program logs automatically include a `func` field whose value is a call path such as `internal.dhcp.Client.Run`.
- At `trace` level, each HTTP stream request additionally logs `remote`, method, URL, protocol, request headers, `Content-Length`, response headers and status, plus the length and up to 32 bytes of hex prefix of the first response chunk.
- Receiving `SIGINT`/`SIGTERM` or an error from any component triggers graceful shutdown: the HTTP server is stopped (waiting up to 5s) and raw sockets are closed; if `auth.dhcp.release_on_exit=true`, a best-effort DHCPRELEASE is sent before exit. The process exits with a non-zero status if any component fails.

### Container deployment recommendations

Typical topology: PON Stick / ONT passthrough port -> switch trunk -> host or router running the container. Create separate L2 networks (bridges) on the host for the auth VLAN and multicast VLAN; do not put both VLANs in the same bridge broadcast domain.

1. Create three independent bridges (example names):
   - `br-auth`: auth VLAN interface + `veth-auth`
   - `br-mc`: multicast VLAN interface + `veth-mc`
   - `br-lan`: LAN interface + `veth-lan`
2. Create three veth pairs (`veth-lan`, `veth-auth`, `veth-mc`) and attach them to the container as appropriate. Use `ip link` inside the container to confirm the actual interface names and set `auth.interface` / `multicast.interface` accordingly; bind `http.listen` to the LAN address.
3. With the three bridges isolated at L2, multicast traffic only enters the multicast interface for processing and does not flood into the auth VLAN; no bridge filter or IGMP snooping is required for isolation.
4. Capabilities: the container needs `CAP_NET_RAW` to create AF_PACKET raw sockets (required for the multicast interface, DHCP transport and auth interface Report sending). It also needs `CAP_NET_ADMIN` to set interface IPv4/MAC address via ioctl (configuring the address after DHCP, `static_apply`, `auth.mac`). Without `CAP_NET_ADMIN`, those operations only log warnings and continue, but `auth.mac` or the static address will not take effect. Use `--cap-add NET_RAW --cap-add NET_ADMIN` or `--privileged`.
5. If the carrier equipment binds the DHCP lease to a MAC address, set a fixed MAC on the auth interface (e.g. `02:00:00:00:00:01`); also avoid running DHCP clients on both the host and the container competing for the same lease.

Example configuration (three NICs in the container):

```yaml
auth:
  interface: eth1
  mode: dhcp
multicast:
  interface: eth2
http:
  listen: 192.0.2.10:80
  enable_status: true
```

Static auth example (no DHCP on the auth interface; fixed IP as the IGMP source):

```yaml
auth:
  interface: eth1
  mode: static
  static_ip: 192.0.2.10/24
  static_apply: false
```

### Tests

```sh
go test ./...
```

Test coverage: Ethernet/VLAN/IPv4/UDP/IGMP encoding, decoding and checksums (including Router Alert/TOS); DHCP message and lease parsing, acquire/renew/release, retransmission and re-acquisition after NAK; IGMP join/leave/delayed leave/rejoin cancels leave/Query response/source IP update/multiple report interfaces (including auth-only); multicast session fan-out, slow subscriber drops oldest packet, same group on different ports, subscription parameter validation; HTTP streaming, `/rtp/` alias, invalid targets, client limit, embedded frontend assets, `/healthz`, WebSocket push and disabled status dashboard; configuration file/environment variables (including env-only, env overrides file, example config loading), auth interface fallback, report interface computation and config validation; logging `func` field formatting.

### License

This project is released under the [MIT License](LICENSE).

Modules actually linked into the Go binary and their licenses (all permissive or weak copyleft; no GPL/AGPL/LGPL/SSPL):

| Dependency | License |
|------------|---------|
| `github.com/spf13/cobra`, `github.com/spf13/afero`, `github.com/inconshreveable/mousetrap` | Apache-2.0 |
| `go.yaml.in/yaml/v3` | MIT / Apache-2.0 (dual-licensed) |
| `github.com/spf13/viper`, `github.com/spf13/cast`, `github.com/sirupsen/logrus`, `github.com/go-viper/mapstructure/v2`, `github.com/pelletier/go-toml/v2`, `github.com/sagikazarmark/locafero`, `github.com/sourcegraph/conc`, `github.com/subosito/gotenv` | MIT |
| `github.com/fsnotify/fsnotify`, `github.com/spf13/pflag`, `golang.org/x/sys`, `golang.org/x/text` | BSD-3-Clause |
| `github.com/gorilla/websocket` | BSD-2-Clause |

Direct frontend dashboard dependencies: `vue`, `element-plus`, `vite` and `@vitejs/plugin-vue` are MIT; `lightningcss` is MPL-2.0 (a Vite build-time CSS processing dependency, not distributed as a standalone tool with the binary). See `webui/package-lock.json` for the complete frontend dependency and license set.

The Go modules actually linked into the final binary can be verified with:

```sh
GOOS=linux GOARCH=amd64 go list -deps \
  -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' \
  ./cmd/iptv-proxy | sort -u
```
