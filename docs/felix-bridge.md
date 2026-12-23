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

ARM64 宿主启动 x86 或 x64 时都检查两个模块，同时指定 `HODLL=libwow64fex.dll` 和 `HODLL64=libarm64ecfex.dll`。ARM64 EXE 交给 ARM64 Wine 尝试，仍可能依赖其他架构的组件。x86_64 开发机只接受 x86、x64。纯 Wayland 会话在用户确认后为应用前缀设置 Wine Graphics 为 `wayland,x11`。默认不启用 DXVK。所有操作都使用 FelixBridge 独立前缀。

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
- 取消首次确认不会建立前缀。安装完成后取消主程序选择会保留安装文件，但不会登记入口。退出前请在应用内保存工作，切换前缀前请单独备份文档。

## 退出、卸载和恢复

下文的 `ID` 来自 `felix-bridge apps`。每款应用使用独立的 Wine 前缀，退出请求可能同时影响该前缀中的其他窗口和托盘任务。请在桌面确认框里列出应用名并提醒用户保存。

| 调用 | 交互约定 |
|---|---|
| `felix-bridge stop ID` | 核对活跃启动器、进程启动时刻、环境和前缀锁。向该前缀请求 `wineboot.exe --end-session`，不发送强制结束信号。已空闲则直接返回 |
| `felix-bridge uninstall ID` | 只预览。显示名称、应用类型、是否含备用前缀及归档动作。提示仍占用磁盘，待用户明确确认 |
| `felix-bridge uninstall ID --confirm CODE` | 用预览返回的 `confirmation` 确认。同一应用的登记或会话改变后应重新预览。保存结果中的 `restoreKey` |
| `felix-bridge restore KEY` | 把归档恢复到原 ID。已有同名登记或目录时拒绝覆盖 |

`stop` 返回 `waiting` 时保留 Dock 任务标识，稍后再次查询 `status`。`reason=check-application` 表示应检查应用内提示和未保存文档。任务仍繁忙或未核实归属时不自动升级为强制操作。不会向旧登记中无法验证的启动器发送请求。

卸载通过同一文件系统上的原子移动，把登记、前缀和可选的 DXVK 副本移到 `$XDG_DATA_HOME/felix-bridge/removed/<restoreKey>`，应用从 `apps` 消失。便携程序源文件、外部文档和其他应用保持原位。此操作不执行第三方卸载器，也不永久删除文件。归档可能含个人数据，按原前缀保护。桌面应在操作完成后刷新列表。

## 进程与内存采样

```sh
felix-bridge report ID
felix-bridge monitor ID 70 > session.jsonl
```

`report` 返回一次 JSON 快照，`monitor` 立即开始，每秒一次，1–3600 次后结束。两者均不启动 Wine。采样按启动器 PID、启动时刻和同用户进程的精确 WINEPREFIX 匹配，包含保留此前缀的脱离父进程的任务。每个 PID 只统计一次，通过 `/proc/PID/smaps_rollup` 读取 PSS，输出不含路径、命令行、环境变量内容或应用 ID。

- `observedProcesses` 是本次确认的进程数，`observedPssKiB` 是能读取的部分之和。桌面总可用内存单列为 `memAvailableKiB`。
- `unknownOwners` 和 `missingPss` 分别表示归属或内存无法核验的数量。权限受限、进程身份或会话变化导致 `complete=false` 时，`pssKiB` 为 null。上层应显示“未测全”。
- 该方法无法识别主动清除前缀标识且脱离启动器的程序。单次 idle 或进程数为 0 不能证明零常驻。真机仍需结合系统进程清单、10 轮文件往返、退出后观察和桌面基线验证。

## 每应用 DXVK 试跑与回退

此版本固定使用 [DXVK 2.7.1 的 Windows 发行包](https://github.com/doitsujin/dxvk/releases/tag/v2.7.1)，限 x86、x64 应用。ARM64 上走 Hangover 的 x64 兼容路径，尚未集成 ARM64EC 原生 DLL。需要支持相应特性的 Vulkan 驱动。不会自动下载组件。

1. 先用常规 Wine 验证应用。备份文档，并预留一份完整前缀和 DLL 的磁盘空间。核验 `dxvk-2.7.1.tar.gz` 的 SHA-256 为 `d85ce7c79f57ecd765aaa1b9e7007cb875e6fde9f6d331df799bce73d513ce87`，解压到可信目录。
2. 运行 `felix-bridge graphics ID trial /absolute/path/dxvk-2.7.1`。首次试跑复制前缀到独立的 alternate，保留符号链接，不复制 wineserver 定位文件。对 x32、x64 共十个 DLL 分别核对摘要，仅在副本内替换。已有副本时复用，发生校验错误时保留原数据并停止。
3. 试跑会启动已登记程序。人工确认窗口、绘制、输入、保存及重开，正常关闭全部窗口。试跑持有维护锁，需在应用内退出。退出码为 0 只说明本次运行正常结束。用 `felix-bridge graphics ID` 查看 backend、canEnable 和 canRollback。
4. 用户确认效果后执行 `felix-bridge graphics ID enable`。切换前复查主入口、DLL 与空闲状态，使用 Linux `renameat2(RENAME_EXCHANGE)` 交换两个目录。以后 `run ID` 使用该配置，启动前再次验证 DLL。执行 `felix-bridge graphics ID rollback` 可换回原 Wine 前缀。文件系统不支持原子交换时拒绝切换。

**两份前缀各自保留内部变更。** 切换不会合并注册表、存档和配置。便携程序所在目录、链接到外部的文件以及云端数据仍由两份前缀共享，回退不会撤销这些位置的变化。不能把副本当作安全沙箱。用 `relink` 更换可执行文件前先回退，旧副本绑定原文件指纹。

## 联调与验收

```sh
go test ./internal/bridge ./cmd/felix-bridge
make probes
felix-bridge test --trusted build/probes/x86.exe build/probes/x64.exe
felix-bridge verify-7z --trusted '/path/to/7-Zip/7z.exe'
```

`make probes` 需要 MinGW-w64 的 i686 与 x86_64 GCC，可用 `MINGW32`、`MINGW64` 指定工具。样本源文件见 `tools/bridge-probe/main.c`。另有 `build/probes/d3d11.exe` 用于离屏 D3D11 清屏和像素读回。它只验证绘制结果，需要独立确认 DLL 加载路径和实际 Vulkan 设备。两个带 `--trusted` 的维护命令会直接执行所给 EXE，仅用于开发者已核验的测试文件，不得用作桌面打开入口。各测试使用单独的 `diagnostics` 前缀。

- **T02** 两个原生控制台程序必须分别完整输出一行 `FELIX-BRIDGE-x86`、`FELIX-BRIDGE-x64` 且返回 0。额外测试覆盖空输出、仅匹配前缀和非零退出。
- **T03 / T04 / T05** 自动测试覆盖损坏 PE、DLL、驱动、EFI、取消、互斥、安装与主程序复用前缀、路径边界和重新定位。模拟安装流程不代表真实混合架构安装成功。
- **T06** 使用 Windows x64 版 `7z.exe` 及其同目录依赖压缩 UTF-8 的 `零件 01.csv`。通过 Go 标准库 `archive/zip` 独立核对名称、数量、CRC 和原始字节，再调用 7-Zip 解压到新目录复核。此项不验证 GUI 中文显示。

在 TB375FC 上仍需实测 Hangover 双模块加载、混合架构安装器、Wayland 窗口及中文输入、热插拔、关闭后十轮进程与 PSS 采样。不要用 x86_64 Wine 测试或 QEMU 启动器测试代替这些结论。

### 本轮开发机验证范围

- 在 x86_64 Linux 上用 Debian Wine 10.0 和 Windows 7-Zip 26.06 x64 通过了控制台文件往返测试。便携程序取消、启动、登记和重开使用了模拟确认框与实际 Wine64，未操作真实图形桌面。
- 云机不能直接运行 32 位 Linux 程序，x86 样本使用 QEMU i386、Wine32 和单独准备的 32 位系统文件。该环境下默认链接基址的样本启动失败，使用 `make probes PROBE32_LDFLAGS=-Wl,--image-base,0x1000000` 重建后得到完整标记和退出码 0。Wine32 的 wineboot 初始化仍有报错，此结果只证明该控制台样本可执行。x64 样本使用独立的 Wine64 前缀。
- Linux ARM64 启动器通过 QEMU AArch64 运行只读检查、桌面入口生成和自动测试。没有在该模拟环境执行 ARM64 Wine 或 FEX。


### 第二阶段开发机验证

- 设置 `FELIX_TEST_DXVK` 为已解压的 2.7.1 绝对目录后运行 `go test -count=1 ./internal/bridge`，可额外覆盖试跑失败、启用、文件损坏拦截和回退。未提供目录时该集成用例跳过。
- 在隔离 Xvfb、Wine64 和 Mesa llvmpipe 软件 Vulkan 环境中核对原生 dxgi、d3d11 DLL 的加载。D3D11 样本创建纹理、清屏、复制并读回预期像素，验证副本试跑、正式启用后运行以及回退。没有使用 TB375FC 的 Mali GPU。
- 两个受控 Windows 窗口分别接受与拒绝会话结束请求。拒绝时程序保留，状态返回 waiting。云机中部分同用户进程不可观测，整组 PSS 总量和零常驻结论仍未核验。
