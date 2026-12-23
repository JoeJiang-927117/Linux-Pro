# Linux-Pro · FelixBridge

面向联想 TB375FC 的 Linux ARM64 桌面组件。两个组件独立运行，均不需要在开机时启动 Wine。

- [Windows 应用兼容层](docs/felix-bridge.md) · 支持双击 EXE、应用菜单、原图标与 Dock 任务查询。每款应用使用独立 Wine 前缀，支持安全退出、可恢复卸载、PSS 监测和 DXVK 试跑。
- [Felix Network](#felix-network) · 桌面 D-Bus 接口、订阅管理和按需代理。

## Felix Network

FelixBridge TB375FC 的桌面网络服务，面向 Debian ARM64。桌面通过系统 D-Bus 请求操作，普通权限的管理进程负责导入、校验和回退，systemd 按需启动独立账户下的 Mihomo。接口对应《FelixBridge TB375FC v2.0》第 17–21 页的第一阶段功能。

**当前适合隔离联调。** 应用代理可在本地模拟节点上做端到端测试。TUN 的内核、权限、双栈、DNS、切网和断开恢复必须在目标设备验证。故障或切换节点时可能回到直连，未提供故障阻断。不要在未加固的开发镜像中使用真实凭据。

## 给桌面开发者

总线名和接口均为 `org.felixbridge.Network1`，对象路径为 `/org/felixbridge/Network1`。支持标准 Introspect。只有部署时指定且 logind 状态为 active 的用户可以调用。上层无需 root 权限，也不应直接控制 systemd 或 Mihomo。

| 方法 | D-Bus 入参 → 出参 | 行为 |
| --- | --- | --- |
| `Status` | `() → (s)` | 返回状态 JSON，连接时会重新探测 |
| `PreviewLocal` | `(ay) → (s)` | 传 YAML 字节，不传文件路径。离线可用 |
| `PreviewURL` | `(s) → (s)` | 下载 HTTPS 订阅并返回预览 JSON |
| `Refresh` | `() → (s)` | 用已保存的订阅 URL 重新预览，仍需确认 |
| `Apply` | `(s) → ()` | 提交预览 token，执行核心配置检查并保存 |
| `Connect` | `(ss) → ()` | 传节点名称和 `tun` 或 `proxy`，也用于切换 |
| `Disconnect` | `() → ()` | 停止本服务启动的核心并清理运行配置，可重复调用 |

### 菜单交互

1. 打开菜单时调用 `Status`。把 `unconfigured`、`disconnected`、`connected`、`limited`、`failed` 分别显示为未配置、已断开、已连接、受限、失败。锁屏时隐藏节点和详情。
2. 用户选取文件或粘贴链接后调用预览。仅显示别名与跳过原因，别名作为纯文本处理。不要记录原始请求、链接或 token。预览示例

   ```json
   {"token":"<一次性标识>","nodes":["成都"],"skipped":[{"index":2,"reason":"UnsupportedOption"}],"unchanged":false}
   ```

   序号从 1 开始。空列表或相同内容没有 token，保留现有配置。每次解析成功后只保留最近一次候选，有效期 5 分钟。用户确认后调用 `Apply`。离线保存只证明配置能通过核心检查。在线更新必须保留同名选中节点，切换、业务探测、落盘任一步失败都会尝试恢复旧连接。
3. 首次连接建议选 `tun`。只有用户明确选择时才用 `proxy`。后者要求应用自行设置 HTTP 或 SOCKS5 代理 `127.0.0.1:17890`，顶部菜单应显示“仅应用代理”。不会替用户修改全局代理变量。
4. 所有操作异步调用。连接期间显示“连接中 / 验证中”，不要阻塞 UI。切换与回退串行执行，建议连接与提交的调用超时为 150 秒。调用成功、失败或超时后重新获取 `Status`，超时不代表后台操作被取消。

   ```json
   {"state":"connected","nodes":["成都"],"selected":"成都","scope":"proxy","canRefresh":true,"updated":1797897600}
   ```

   `updated` 为配置提交的 Unix 秒数。失败时查看 `reason` 或 D-Bus 错误名 `org.felixbridge.Network1.Error.<代码>`。未测的延迟、速率不要填 0。无后台轮询，断开后不会自动重连。

| 常见代码 | 上层处理 |
| --- | --- |
| AccessDenied | 检查当前登录用户、logind 和部署配置 |
| InvalidURL / DownloadFailed / ImportLimit / InvalidSubscription | 检查输入或改用本地文件，保留旧配置 |
| StalePreview / UnknownNode | 重新预览或选节点。更新删掉当前节点时先手动断开再提交 |
| CoreMissing / CoreRejected / StartFailed | 检查核心文件、版本、服务单元和 polkit |
| TunUnavailable / TunInUse | 检查 TUN 设备与接口占用，禁止静默降级 |
| ProbeNotConfigured / CoreUnavailable / ProbeFailed | 检查受控测试地址、核心状态和节点连通性 |
| RollbackFailed / CleanupRequired | 告知恢复失败，重试断开并人工检查路由、DNS 和服务状态 |

部署后可用以下只读调用确认桌面接入。不要把含密钥的订阅当作命令行参数。

```sh
gdbus call --system --dest org.felixbridge.Network1 \
  --object-path /org/felixbridge/Network1 --method org.felixbridge.Network1.Status
```

## 构建与测试

在 Linux 构建机上使用 Go 1.24+、Make 和 dbus-run-session。从仓库根目录运行

```sh
make build                          # build/arm64/ 下的两个程序
make test                           # 单元测试 + 隔离的 D-Bus 会话
MIHOMO_BIN=/absolute/path/to/mihomo make test
make install DESTDIR="$PWD/build/rootfs"
```

第三条需提供与**构建机**架构匹配且已核验的 Mihomo，未设置时会跳过真实核心测试。测试使用回环端口 17890 和 19090、临时 TLS 证书和本地 HTTP CONNECT 节点。它对两种配置执行 `mihomo -t`，仅启动应用代理，验证控制密钥、真实转发与 204/200 判定。不会创建 TUN 或修改系统路由。两个构建目标默认生成 ARM64 文件，原生 x86_64 联调可用 `GOARCH=amd64 make build`。

## 集成进目标镜像

`make install` 仅把管理程序、账户定义、systemd 单元、D-Bus 激活策略与 polkit 规则装入临时目录。它不会下载核心或启动服务。请在 Debian 镜像构建阶段完成下列配置。

- 提供 systemd、logind、systemd-sysusers、系统 D-Bus、polkit、CA 证书和网络诊断工具。由 sysusers 创建 `felix-manager` 和 `felix-net` 两个系统用户。
- 核对上游版本与 SHA-256 后将 Linux ARM64 Mihomo 安装到 `/usr/local/bin/mihomo`，权限 0755。联调版本为 v1.19.35。无需在线下载 Geo 数据、外部规则或 Web 面板。
- 由管理员创建 `/etc/felix-network.conf`，写入实际桌面用户名和由自己控制的公网 HTTPS 204 探测端点。示例域名仅占位，探测地址不应携带凭据。端点应能核对预期出口并拒绝不符合策略的请求。

  ```ini
  FELIX_OWNER=desktop
  FELIX_PROBE_URL=https://probe.example.org/generate_204
  ```

- 启动目标系统后由 D-Bus 按需激活管理服务，无须 enable 核心。检查内核 `CONFIG_TUN=y` 或加载匹配模块，确认 `/dev/net/tun` 可用。只有 TUN 单元拥有 CAP_NET_ADMIN。应用代理单元不具备该权限。
- 在目标测试系统运行 `systemd-analyze verify felix-network-manager.service felix-network.service felix-network-proxy.service`。用无真实凭据的样本核验首次离线导入、真实连接、无权限拒绝、异常退出、重启和菜单恢复。对比连接前、连接中、断开后的双栈路由、策略规则、DNS 与防火墙，复测热点切换及挂起唤醒。

### 数据与范围

- 只导入直接列出的 `proxies`，最多 1 MiB、512 个节点，拒绝 YAML 别名、重复字段和多文档。HTTPS 下载仅限 443，不跟随重定向，检查解析结果并直接连接已检查的公网 IP。只使用可信提供商，节点主机本身可指向内网。
- 支持部分 Shadowsocks AEAD、Trojan、HTTP、SOCKS5 和 TCP/TLS VLESS、VMess。未知传输、插件、关闭证书验证的节点会被跳过。普通 HTTP 和 SOCKS5 不保证链路加密。外来控制端口、脚本、分组与规则均不执行。
- 单用户快照 `/var/lib/felix-network/snapshot.json` 权限 0600，包含**明文凭据**，需要受保护的存储。运行配置在 `/run/felix-network/config.yaml`，只写入选中节点。控制接口限 `127.0.0.1:19090`，每次启动随机生成密钥。应用代理端口可被同机其他进程使用。
- 使用固定分流规则，本地回环和常用私网 IP 直连，其余交给所选节点。TUN 使用 `felix0`、自动路由和 DNS 劫持，模板中的 DoH 为 `https://1.1.1.1/dns-query`。探测通过指定接口或本地代理发送，结果只代表本次探测。停止时由 Mihomo 撤销自身配置，管理器检查 TUN 是否消失，不批量清理系统规则。
- 首版未实现桌面 UI、自动更新、登录自连、流量统计或断网保护。授权按用户 UID 与 logind 活跃状态判断，同一用户运行的程序属于同一信任范围。暂未实现按会话隔离或登出自动断开，共用设备切换用户前应先断开。
