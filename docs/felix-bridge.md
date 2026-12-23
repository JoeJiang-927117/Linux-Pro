# FelixBridge · Windows 应用兼容层

`felix-bridge` 是普通用户启动的 Linux 程序。文件管理器交给它一个本地 EXE，用户确认后才启动 Wine。没有常驻服务、自动下载、开机预热或全局文件关联变更。与 Felix Network 没有运行依赖。

**只打开可信程序。** Wine 前缀用于分开注册表和虚拟 C 盘，应用仍可能读写当前用户能访问的 Linux 文件。静态检查不能证明文件安全，SHA-256 只用于检测文件内容变化。同目录 DLL、联网行为和运行时本身需要另行审核。拒绝以 root 用户启动 Windows 程序。

## 构建与装入镜像

Linux 构建机需 Go 1.24+ 和 Make。仓库根目录运行

```sh
make build
make install DESTDIR="$PWD/build/rootfs"
```

默认目标为 ARM64，产物为 `build/arm64/felix-bridge`，镜像内路径为 `/usr/local/bin/felix-bridge`。上述目标还会构建网络组件。只需兼容层时可单独构建

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o build/arm64/felix-bridge ./cmd/felix-bridge
```

运行镜像另需已核验配套的 [Hangover / Wine + FEX](https://github.com/AndreRH/hangover)、Zenity 和图形驱动。它们不随源码打包。普通桌面用户登录后运行

```sh
felix-bridge doctor
felix-bridge desktop
```

`doctor` 只查找候选文件和会话变量，不运行 Wine。空路径表示未找到，出现路径也不证明版本匹配或 FEX 能加载。默认从 PATH 查找 `wine` 和 `wineserver`。自定义安装时为**桌面会话**提供以下环境变量。

| 变量 | 约定 |
|---|---|
| FELIX_WINE | 可信 Wine 启动器的绝对路径，不接受附加命令行参数 |
| FELIX_WINESERVER | 同一安装中的 wineserver 绝对路径 |
| FELIX_FEX_DIR | 可选的模块检测目录，仍需由 Hangover 安装这些 DLL 并使其可加载 |
| XDG_DATA_HOME | 可选，默认用用户主目录下的 `.local/share` |

ARM64 宿主启动 x86 或 x64 时都检查两个模块，同时指定 `HODLL=libwow64fex.dll` 和 `HODLL64=libarm64ecfex.dll`。ARM64 EXE 交给 ARM64 Wine 尝试，仍可能依赖其他架构的组件。x86_64 开发机只接受 x86、x64。纯 Wayland 会话在用户确认后为应用前缀设置 Wine Graphics 为 `wayland,x11`。不会安装 DXVK 或改动用户的默认 Wine 前缀。

## 给桌面和 Dock 开发者

`desktop` 在用户的 `applications` 目录登记 `org.felixbridge.Windows.desktop`，使用单文件占位符 `%f`。已有自定义文件会被保留。在文件管理器的“打开方式”中选 FelixBridge，由用户决定是否设为默认。需要刷新缓存时可在用户会话中执行 `update-desktop-database` 并指定该目录。

前端应使用参数数组异步启动，避免拼接 shell 字符串。不要将 `inspect` 路径、应用列表或命令参数写入公开日志。查询结果和成功登记记录以 JSON 写到 stdout，错误说明写到 stderr 并返回非零。取消确认不输出登记记录，前端应刷新 `apps`，不要仅凭退出码显示“安装成功”。

| 命令 | 接入行为 |
|---|---|
| `inspect FILE` | 只读检查本地普通 EXE。返回 path、machine、bits、subsystem、imports、managed 和 sha256。普通导入表是依赖线索，不代表 DLL 缺失。managed 为 true 时注意 AnyCPU 等例外 |
| `open FILE` | 显示完整路径、架构与前缀 ID。可取消、直接运行或改选安装。直接运行保留原工作目录，成功退出后登记 |
| `install FILE` | 明确进入安装流程。安装退出后等同一前缀的 Wine 客户端结束，再由用户选一个主 EXE。必须位于该前缀的 drive_c 内。退出安装程序自动打开的应用后才会显示选择器 |
| `apps` | 列出已登记应用及运行环境，不枚举虚拟盘内的全部 EXE |
| `run ID` | 使用已确认入口和原前缀。文件摘要或运行环境不一致时拒绝启动 |
| `relink ID FILE` | 用户确认新入口后保留 ID 和前缀，不运行该 EXE。已安装应用仍须位于原虚拟盘内 |
| `status ID` | 仅按需读取启动器会话。返回 busy、idle 或 unknown。不要把 idle 标注成“内存已全部释放” |

例如，文件名包含中文、空格和括号时仍只传一个参数。

```sh
felix-bridge inspect "$HOME/Downloads/示例 (x64).exe"
felix-bridge open "$HOME/Downloads/示例 (x64).exe"
felix-bridge apps
```

### 运行与恢复

- 每个应用的目录为 `$XDG_DATA_HOME/felix-bridge/apps/<id>/`。初次登记的 ID 由打开方式及绝对路径生成。移动文件后请使用 `relink`，再次 `open` 新路径会分配新 ID。已安装入口相对 `prefix/drive_c` 保存。安装器和选中的主程序共用前缀。
- 同一前缀串行执行。第二次启动返回忙提示，其他应用不受影响。新前缀按 2 GiB、已有前缀按 128 MiB 检查剩余空间，这是初始门槛，无法预估安装器实际需求。入口、前缀和会话记录保存在用户目录，不写到 Git。
- 命令在前台等待程序及 `wineserver -w`。busy 表示前缀锁与启动器 PID、启动时刻吻合。idle 只表示上次等待完成且当前锁空闲。未完成的记录或无法确认的进程身份按 unknown 处理。启动器异常退出后，下次启动先等旧 Wine 会话结束。不会按进程名批量结束任务。
- 取消首次确认不会建立前缀。安装完成后取消主程序选择会保留安装文件，但不会登记入口。当前版本没有自动卸载、强制停止、前缀版本回滚或 PSS 验收功能。请从应用内正常保存并退出。

## 联调与验收

```sh
go test ./internal/bridge ./cmd/felix-bridge
make probes
felix-bridge test --trusted build/probes/x86.exe build/probes/x64.exe
felix-bridge verify-7z --trusted '/path/to/7-Zip/7z.exe'
```

`make probes` 需要 MinGW-w64 的 i686 与 x86_64 GCC，可用 `MINGW32`、`MINGW64` 指定工具。样本源文件见 `tools/bridge-probe/main.c`。两个带 `--trusted` 的维护命令会直接执行所给 EXE，仅用于开发者已核验的测试文件，不得用作桌面打开入口。各测试使用单独的 `diagnostics` 前缀。

- **T02** 两个原生控制台程序必须分别完整输出一行 `FELIX-BRIDGE-x86`、`FELIX-BRIDGE-x64` 且返回 0。额外测试覆盖空输出、仅匹配前缀和非零退出。
- **T03 / T04 / T05** 自动测试覆盖损坏 PE、DLL、驱动、EFI、取消、互斥、安装与主程序复用前缀、路径边界和重新定位。模拟安装流程不代表真实混合架构安装成功。
- **T06** 使用 Windows x64 版 `7z.exe` 及其同目录依赖压缩 UTF-8 的 `零件 01.csv`。通过 Go 标准库 `archive/zip` 独立核对名称、数量、CRC 和原始字节，再调用 7-Zip 解压到新目录复核。此项不验证 GUI 中文显示。

在 TB375FC 上仍需实测 Hangover 双模块加载、混合架构安装器、Wayland 窗口及中文输入、热插拔、关闭后十轮进程与 PSS 采样。不要用 x86_64 Wine 测试或 QEMU 启动器测试代替这些结论。

### 本轮开发机验证范围

- 在 x86_64 Linux 上用 Debian Wine 10.0 和 Windows 7-Zip 26.06 x64 通过了控制台文件往返测试。便携程序取消、启动、登记和重开使用了模拟确认框与实际 Wine64，未操作真实图形桌面。
- 云机不能直接运行 32 位 Linux 程序，x86 样本使用 QEMU i386、Wine32 和单独准备的 32 位系统文件。该环境下默认链接基址的样本启动失败，使用 `make probes PROBE32_LDFLAGS=-Wl,--image-base,0x1000000` 重建后得到完整标记和退出码 0。Wine32 的 wineboot 初始化仍有报错，此结果只证明该控制台样本可执行。x64 样本使用独立的 Wine64 前缀。
- Linux ARM64 启动器通过 QEMU AArch64 运行只读检查、桌面入口生成和自动测试。没有在该模拟环境执行 ARM64 Wine 或 FEX。
