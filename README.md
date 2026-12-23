# iptv-proxy

面向“认证与组播分离”场景（如中国联通 3964 TR-069/认证 VLAN + 3996 组播 VLAN）的 IPTV 组播转 HTTP 代理。

核心特点：

- **独立认证接口与组播接口**：认证接口支持 `dhcp` 和 `static` 两种模式，拿到/指定的 IP 用作 IGMP Report 的源 IP；组播接口不配置 IP，直接通过 AF_PACKET raw socket 发送/接收 IGMP 与组播以太帧。
- **自定义 IGMP 源**：IGMPv2 Membership Report / Leave 的源 IP 使用认证接口 DHCP 租约（或静态 IP），源 MAC 可配置，从而满足 OLT/BNG 侧对 DHCP 租约/源 IP 的校验。
- **udpxy 兼容 HTTP 接口**：`/udp/<multicast-ip>:<port>` 与 `/rtp/<multicast-ip>:<port>`，支持多客户端复用同一组播流、慢客户端丢旧包、最大客户端限制。
- **实时状态面板（WebSocket 推送）**：`/status` 既是嵌入式 Vue3 + Element Plus 前端页面，也是 WebSocket 端点；服务端主动按 `http.status_interval` 推送 JSON 快照，页面实时展示认证 IP、客户端、活跃会话、吞吐曲线与会话明细。前端构建产物通过 `go:embed` 打包进二进制。
- **多接口容器友好**：三个网络接口（认证、组播、LAN）分别接入三个独立 bridge，不需要在 RouterOS 上桥接 3964/3996，也不需要 bridge filter 隔离泛洪。
- **单文件静态二进制**：纯 Go + 标准库系统调用实现，无 cgo，便于部署到 RouterOS 容器（ARM64）。

## 目录结构

```
cmd/iptv-proxy/          命令行入口（cobra）
internal/app/            组件装配与优雅退出
internal/config/         配置加载（viper）与校验
internal/dhcp/           DHCPv4 客户端（纯 Go：DISCOVER/OFFER/REQUEST/ACK/RENEW/REBIND/RELEASE）及 Linux AF_PACKET 传输
internal/igmp/           IGMPv2 组成员管理、Query 响应、组播 UDP 分发
internal/packet/         Ethernet/VLAN/IPv4/UDP/IGMP 报文编解码与校验和
internal/proxy/          组播会话与订阅者管理（fan-out、慢客户端丢包）
internal/server/         HTTP 服务（udpxy 兼容接口、/status、/healthz）
internal/netio/          Linux 接口 IPv4 地址/MAC 设置（ioctl）
internal/raw/            Linux AF_PACKET raw socket 封装
internal/logging/        logrus 封装，日志自动附带 func 字段
webui/                   Vue3 + Vite + Element Plus 状态面板源码，dist 通过 go:embed 嵌入
```

## 构建

```sh
# 本地测试
go test ./...

# Linux ARM64 静态二进制（RouterOS 容器）
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
  -ldflags "-s -w -X main.version=$(git describe --tags --always 2>/dev/null || echo dev)" \
  -o dist/iptv-proxy ./cmd/iptv-proxy

# 或用 Makefile
make build

# 修改前端后重新构建并嵌入（需要 Node.js/npm；构建产物 webui/dist 会随仓库编译进二进制）
make web-build
```

前端本地开发：`make web-dev`（Vite 开发服务器会把 `/status` 的 HTTP/WebSocket 代理到 `http://127.0.0.1:4022`）。`webui/dist` 已随项目保存，因此只构建 Go 二进制时不需要 Node.js。

Docker 镜像（多阶段构建）可直接使用仓库根目录 `Dockerfile`，默认入口 `/usr/local/bin/iptv-proxy -c /etc/iptv-proxy/config.yaml`。

### 发布（GitHub Actions）

推送 `vX.Y.Z` 格式的 tag（如 `v0.1.0`）会触发 `.github/workflows/release.yml`：

- 二进制矩阵：`linux/amd64`、`linux/arm64`，产物为 `iptv-proxy_<version>_linux_<arch>.tar.gz`，随 Release 一起上传并生成 `SHA256SUMS`。
- 镜像矩阵：`linux/amd64`、`linux/arm64` 分别构建并以 digest 推送到 GHCR，然后合并为多架构 manifest：
  - `ghcr.io/<owner>/<repo>:vX.Y.Z`
  - `ghcr.io/<owner>/<repo>:X.Y.Z`
  - `ghcr.io/<owner>/<repo>:latest`（仅在当前 tag 是仓库中最新 `vX.Y.Z` 版本时更新）
- GitHub Release 自动生成发布说明；仅最新版本会被标记为 Latest。

## 配置

参考 `configs/config.example.yaml`。

### 环境变量

**所有配置项都支持通过环境变量设置**，前缀为 `IPTV_PROXY_`，配置路径中的 `.` 替换为 `_` 并转为大写。优先级：`--log-level` 等命令行参数 > 环境变量 > 配置文件 > 默认值。只使用环境变量时可以不传 `-c/--config`。

| 环境变量 | 对应配置项 | 默认值 / 示例 |
|----------|------------|---------------|
| `IPTV_PROXY_LOG_LEVEL` | `log.level` | `info`（`trace`/`debug`/`info`/`warn`/`error`） |
| `IPTV_PROXY_AUTH_INTERFACE` | `auth.interface` | 必填，如 `eth1` |
| `IPTV_PROXY_AUTH_MAC` | `auth.mac` | 空（例：`26:E3:48:E1:83:DD`） |
| `IPTV_PROXY_AUTH_MODE` | `auth.mode` | `dhcp`（`dhcp` / `static`） |
| `IPTV_PROXY_AUTH_STATIC_IP` | `auth.static_ip` | 空（例：`10.242.65.102/17` 或裸 IP） |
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
IPTV_PROXY_HTTP_LISTEN=10.244.215.4:80 \
IPTV_PROXY_HTTP_STATUS_INTERVAL=1s \
./iptv-proxy
```

### 认证接口（`auth`）

- `auth.interface`：认证接口名（容器内看到的网卡名）。
- `auth.mode`：
  - `dhcp`：通过认证接口发送 DHCP 请求（**AF_PACKET 广播，接口无 IP 时也可工作**），拿到租约 IP、子网掩码、网关、租期；T1/T2 自动续租/重绑定；租约 IP 自动作为 IGMP 源 IP。默认带广播标志、Option 61（1+MAC）、PRL、Hostname。
  - `static`：使用 `auth.static_ip` 作为 IGMP 源 IP。`static_ip` 支持 CIDR（如 `10.242.65.102/17`），或写裸 IP 并配 `auth.static_prefix`（默认 24）。
- `auth.static_apply`（默认 `true`）：static 模式下是否同时通过 ioctl 给认证接口配置该 IPv4 地址/掩码（需要 `CAP_NET_ADMIN`，失败仅告警继续）。
- `auth.mac`：可选，设置认证接口 MAC 后再进行 DHCP/IGMP（DHCP 客户端 MAC 与 IGMP 源 MAC 都会使用它；若 OLT 绑定 MAC 需要保持与原租约一致）。
- `auth.dhcp.retry_interval`：DHCP 重传间隔（默认 5s）。
- `auth.dhcp.hostname` / `vendor_class`：DHCP Option 12 / 60。
- `auth.dhcp.release_on_exit`：退出时是否发送 DHCPRELEASE。

DHCP 成功后会通过 ioctl 配置认证接口地址（若容器缺少 `CAP_NET_ADMIN` 会告警但继续，因为 IGMP 原始帧自带源 IP，不依赖内核地址）。

### 组播接口（`multicast`）

- `multicast.interface`：组播接口名；程序在其上打开 AF_PACKET/SOCK_RAW 套接字，自己构造/解析 Ethernet/IPv4/IGMP 帧。
- `multicast.source_mac`：IGMP 帧源 MAC；默认使用认证接口 MAC（或 `auth.mac`）。如果 OLT 同时校验 IGMP 源 MAC 与 DHCP 租约 MAC，请保证它与认证接口一致。
- `multicast.report_interval`：周期重发 IGMPv2 Report 的间隔（默认 30s）。
- `multicast.leave_delay`：最后一个订阅者离开后延迟发送 Leave 的时间（默认 2s；延迟内重新加入会取消 Leave）。
- `multicast.max_query_delay`：响应 OLT IGMP Query 的最大随机延迟上限（默认 5s；查询自带 Max Resp Time 更小时以查询为准）。
- `multicast.send_leave`：最后订阅者离开时是否发送 IGMPv2 Leave。
- `multicast.buffer_size`：每个 HTTP 订阅者的包缓冲队列长度（默认 256；满时丢最旧包并计数）。
- `multicast.read_buffer_bytes`：socket 接收缓冲（默认 4 MiB）。

行为说明：

- 首次加入组时立即发送 IGMPv2 Membership Report，目的地址为组播组地址。
- 收到 IGMP Query（v1/v2 General、v2 Group-Specific、v3 基本解析）后，对匹配的活动组按随机延迟回复 Report。
- 源 IP 变化（DHCP 续租/重绑定得到新地址或静态源切换）时，会自动对活动组重发 Report。
- 收到的组播 UDP 帧通过原始 Ethernet 帧解析（支持 802.1Q/802.1ad VLAN 标签），按 `(group, dst_port)` 分发给订阅者。

### HTTP（`http`）

- `http.listen`：监听地址（默认 `0.0.0.0:4022`）。
- `http.content_type`：响应 `Content-Type`（默认 `video/mpeg`）。
- `http.max_clients`：最大并发订阅数（0 表示不限制；超限返回 503）。
- `http.enable_status`：是否开启 `/status` 页面与 WebSocket 推送（默认 true；关闭时 `/status` 返回 404，`/` 退化为纯文本说明）。
- `http.status_interval`：WebSocket 状态快照主动推送间隔（默认 `1s`）。

接口：

- `GET /udp/<multicast-ip>:<port>`：udpxy 风格组播流转 HTTP。
- `GET /rtp/<multicast-ip>:<port>`：同 `/udp/` 的别名。
- `GET /status`（普通浏览器请求）：返回嵌入二进制的 Vue3 实时监控页面。
- `GET /status`（`Upgrade: websocket`）：WebSocket 端点，连接建立后立即推送一次状态快照，之后每 `http.status_interval` 主动推送；JSON 包含 `version`、`uptime`、`uptime_seconds`、`time`、`lease_ip`、`clients`、`sessions[]`、`totals{sessions,packets,bytes,dropped}`。
- `GET /`：`enable_status=true` 且为 GET/HEAD 时同样返回监控页面，否则返回文本说明。
- `GET /healthz`：健康检查，返回 `ok`。

示例：

```sh
# 浏览器打开实时状态面板
open http://10.244.215.4:4022/status

# 或用任意 WebSocket 客户端观察推送
websocat ws://10.244.215.4:4022/status

ffplay http://10.244.215.4:4022/udp/239.3.1.1:5000
```

## RouterOS 容器部署建议

拓扑：PON Stick -> 交换机 trunk -> RouterOS（`sfp-sfpplus1`），在 RouterOS 上分别建 VLAN 接口；不要把 3964/3996 放进同一个 bridge：

1. 创建三个独立 bridge（示例名）：
   - `br-cu-auth`：成员 `sfpp1-vlan3964` + `veth-iptv-auth`
   - `br-cu-mc`：成员 `sfpp1-vlan3996` + `veth-iptv-mc`
   - `bridge1`（LAN）：成员 `veth-iptv-lan`（以及原有 LAN 口）
2. 创建三个 veth 对（`veth-iptv-lan`、`veth-iptv-auth`、`veth-iptv-mc`），在容器配置中 `interface=veth-iptv-lan,veth-iptv-auth,veth-iptv-mc`。容器内依次是 `eth0`(LAN)、`eth1`(auth)、`eth2`(mc)（以容器内实际 `ip link` 为准，填到配置 `auth.interface`/`multicast.interface`，`http.listen` 绑定 LAN 地址）。
3. 删除原来的 `br-iptv` 与 3964/3996 之间的 bridge filter/IGMP snooping 依赖：三个 VLAN 二层完全隔离，3996 组播只会进入组播接口由程序处理，不会再泛洪到 3964。
4. 容器需要 `CAP_NET_RAW`（创建 AF_PACKET raw socket）；如需程序自动设置接口 IP/MAC，还需要 `CAP_NET_ADMIN` 或 `privileged=yes`。仅靠 raw socket 发 IGMP/收组播时，内核接口不需要配置 IP。
5. 如果 OLT 绑定 DHCP 租约 MAC，可保持/设置认证网卡 MAC（例如原 RouterOS DHCP 客户端使用的 `26:E3:48:E1:83:DD`）；停掉原 RouterOS 上的 DHCP 客户端，改由容器内 `iptv-proxy` 的 DHCP 客户端获取租约，避免多个客户端抢同一个租约。

示例配置（容器内三网卡）：

```yaml
auth:
  interface: eth1
  mode: dhcp
multicast:
  interface: eth2
http:
  listen: 10.244.215.4:80
  enable_status: true
```

静态认证示例（认证接口不跑 DHCP，固定 IP 作为 IGMP 源）：

```yaml
auth:
  interface: eth1
  mode: static
  static_ip: 10.242.65.102/17
  static_apply: false
```

## 测试

```sh
go test ./...
```

测试覆盖：Ethernet/VLAN/IPv4/UDP/IGMP 报文编解码与校验和、DHCP 报文与状态机（DISCOVER/OFFER/REQUEST/ACK/NAK/重传/续租/Release）、IGMP Join/Leave/延迟离开/Query 响应/源 IP 更新、组播会话 fan-out/慢客户端丢包/客户端上限、HTTP 流式转发/目标校验/嵌入式前端资源/WebSocket 状态主动推送、配置加载（dhcp/static）与日志 func 字段格式。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。

第三方依赖许可证（仅列出直接/构建期依赖，均为宽松或弱 copyleft，不含 GPL/AGPL/LGPL/SSPL）：

| 依赖 | 许可证 |
|------|--------|
| `github.com/spf13/cobra`、`github.com/spf13/afero`、`github.com/inconshreveable/mousetrap`、`go.yaml.in/yaml/v3` | Apache-2.0 |
| `github.com/spf13/viper`、`github.com/spf13/cast`、`github.com/sirupsen/logrus`、`github.com/gorilla/websocket`、`github.com/fsnotify/fsnotify`、`github.com/spf13/pflag`、`golang.org/x/sys`、`golang.org/x/text` | MIT / BSD-3-Clause |
| `vue`、`element-plus`、`vite`、`@vitejs/plugin-vue` | MIT |
| `lightningcss`（Vite 构建期 CSS 处理依赖，不随二进制发布） | MPL-2.0（弱 copyleft，仅构建期） |

Go 最终二进制中实际链接的模块清单可通过 `go list -deps -f '{{with .Module}}{{.Path}} {{.Version}}{{end}}' ./cmd/iptv-proxy` 核查。
