# XKVM

[English](README.en.md) | [简体中文](README.md)

XKVM 是一个高性能、开源、100% 本地的 KVM-over-IP 解决方案，运行在完整的 Linux 系统上。它提供远程键鼠输入、1080p 60fps的硬件编码视频流，用于远程管理机器。

这玩意目前只适配我自己搓的Radxa Zero 3 (rk3566) + tc358743 HDMI-CSI采集卡的KVM平台。采集卡硬件的立创开源地址[在此](https://oshwhub.com/gth38/hdmi-csi)。可以比较简单地移植到其他rk平台。

## 概述

XKVM基于JetKVM，删掉依大托我用不到的功能，比如云端连接，网络配置，设备管理等等（毕竟跑在一个完整的linux而非buildroot上）。添加了2M - 20M的码率调整以及H.265编码，可自定义GPIO的ATX电源控制与监控。同时还基于Tauri增加了Linux，Windows和MacOS的前端本地应用，用来解决使用tailscale等VPN进行跨LAN连接时恼人的浏览器WebRTC安全限制。

项目主要开发目的为个人自用，随时弃坑。其他细节见英文版readme。

## 发布包

XKVM 当前发布包分为三类：

| 包 | 安装位置 | 作用 |
|---|---|---|
| `xkvm_<version>_arm64.deb` | XKVM 设备 | 主 XKVM 服务包。包含 KVM 服务、WebUI、视频采集/编码、USB HID 控制、虚拟媒体、GPIO 电源控制等设备端功能。 |
| `xkvm-host-agent-<version>-*.rpm` | 被控主机，需要主机指标监控或 VFD 显示指标时安装 | 可选的主机端指标上报工具。它会把 CPU、内存、GPU、温度、网络、运行时间、失败的 systemd 单元状态等信息发送给 XKVM 的主机指标监听端。 |
| `XKVM-Connector_<version>_aarch64.dmg` | Apple Silicon macOS 客户端 | 可选的 macOS 原生前端。适合想用桌面应用，或需要绕开 VPN/跨 LAN 场景下浏览器 WebRTC 限制时使用。 |

大多数用户只需要在 XKVM 设备上安装 Debian 包。Host agent 和 macOS connector 都是针对特定场景的可选配套包。

在「设置 → 常规」更新后端时，由设备下载最新的 ARM64 Debian 包。下载没有总时限，连续 60 秒未收到数据才判定停滞。遇到停滞、断流或临时服务器错误时最多尝试 3 次。取消后再次下载同一包也能续传；服务器不支持续传时从头下载。安装前会核对发布包大小、SHA-256、包名、版本、架构和归档完整性。缺少校验信息时，界面提供手动下载入口。

## 配置文件路径

XKVM 遵循标准 Linux FHS 规范，路径可通过环境变量覆盖。

| 路径 | 环境变量 | 用途 |
|---|---|---|
| `/etc/xkvm/` | `XKVM_CONFIG_DIR` | 配置文件 |
| `/var/lib/xkvm/` | `XKVM_DATA_DIR` | 数据文件 |

主要文件：

| 文件 | 说明 |
|---|---|
| `/etc/xkvm/kvm_config.json` | 主配置（USB、视频、认证、宏等） |
| `/etc/xkvm/tls/` | TLS 证书 |
| `/etc/xkvm/.native-debug-mode` | 创建此文件启用 native 调试模式 |
| `/var/lib/xkvm/images/` | 虚拟介质镜像（ISO/磁盘） |

通过 systemd 运行时，目录由 `ConfigurationDirectory` 和 `StateDirectory` 自动创建。

## `/etc/xkvm/kvm_config.json` 选项

**本版本使用分组配置，不自动迁移旧文件。** 升级前先另存现有配置，再按[无密码配置示例](kvm_config.example.json)填写。示例明确选择了 `auth.mode: "noPassword"`；新装、重置或没有设置 `auth.mode` 时仍进入首次设置。请先确认访问方式、GPIO 引脚与极性、PWM 路由、USB 身份和功能、VFD 路径及键盘宏，再重启服务。独立的 Tauri 客户端需要同步更新。

Debian 包将示例放在 `/usr/share/doc/xkvm/kvm_config.example.json`，不会覆盖实际配置。若自定义过事件日志保留策略，请在首次启动前填好 `host_event_log.max_days` 和 `host_event_log.max_mib`，以免按默认值清理历史记录。

表中用点号表示 JSON 层级，例如 `video.bitrate_kbps` 位于 `video` 对象内。缺失字段使用内置默认值；未知字段忽略，下一次保存时会丢弃。省略 `usb.identity.serial_number` 时使用设备 ID。

| 键 | 简介 | 取值 |
|---|---|---|
| `web.public_ipv4_endpoint`<br>`web.public_ipv6_endpoint` | 公网 IP 查询端点 | 返回纯文本 IP 的 URL/域名；<br>`""` 表示禁用该地址族 |
| `auth.mode` | 本地认证模式 | `""`, `"password"`, `"noPassword"` |
| `auth.hashed_password`<br>`auth.token` | 本地认证凭据 | 字符串，由本地认证逻辑维护 |
| `web.loopback_only` | 本地访问仅绑定 loopback | 布尔值 |
| `web.tls_mode` | HTTPS 证书模式 | `""`, `"self-signed"`, `"custom"` |
| `default_log_level` | 默认日志级别 | `DISABLE`, `NOLEVEL`, `PANIC`, `FATAL`,<br>`ERROR`, `WARN`, `INFO`, `DEBUG`, `TRACE` |
| `video.bitrate_kbps` | 视频码率 | 1000–20000 kbps，默认 5000；VBR 为上限（目标取一半），CBR 为目标 |
| `video.rate_control` | 码率控制 | `vbr`（默认）或 `cbr` |
| `video.gop` | 周期关键帧间隔 | 30（默认）、60、120 或 300 帧；PLI/FIR 可提前触发 IDR |
| `video.performance_mode` | 编码器性能模式 | 默认 `true`。有视频会话和输入信号时请求系统允许的最高 RKVENC 频率 |
| `video.max_reencode` | 最大重编码次数 | 0（默认，关闭）至 3。1 可恢复原来的重编码上限 |
| `video.pacing_ms` | RTP 帧内调度窗口 | 0（默认，立即发送）、2、4 或 8 ms |
| `video.playout_max_ms` | RTP 播放延迟上限提示 | 0 ms（默认）、10、20、50 ms 或 `null`（自动，不发送）；未协商时回退到自动，已有配置保持不变 |
| `video.codec` | 视频编码器 | `-1` = 自动（按客户端 SDP 顺序），`0` = H.264，`1` = H.265 |
| `native_max_restart_attempts` | Native 连续重启次数上限 | `0` 使用默认值 5；稳定运行 60 秒后清零 |
| `keyboard.layout` | 键盘映射 | `cs-CZ`, `da-DK`, `de-CH`, `de-DE`, `en-UK`,<br>`en-US`, `es-ES`, `nl-BE`, `fr-CH`, `fr-FR`,<br>`it-IT`, `ja-JP`, `nb-NO`, `sv-SE` |
| `keyboard.macros` | 保存的键盘宏 | `{id,name,sort_order,steps}` 数组；<br>最多 25 个宏、每个宏 10 步、每步 10 个按键 |
| `video.edid` | 保存的 HDMI EDID | UI 保存的 EDID hex/base64 字符串 |
| `jiggler.enabled` | 启用鼠标 jiggler | 布尔值 |
| `jiggler` | 鼠标 jiggler 调度/限制 | `{enabled,inactivity_limit_seconds,jitter_percentage,`<br>`schedule_cron_tab,timezone}`；<br>时区为 IANA/`UTC` |
| `usb.identity` | USB gadget 身份信息 | `{vendor_id,product_id,serial_number,`<br>`manufacturer,product}`；<br>ID 为 `0x1d6b` 这类十六进制字符串 |
| `usb.devices` | USB gadget 功能开关 | `{absolute_mouse,relative_mouse,`<br>`keyboard,mass_storage}` 布尔值 |
| `gpio.power`<br>`gpio.reset`<br>`gpio.power_led`<br>`gpio.hdd_led` | GPIO ATX/LED 映射 | `chip` 字符串、`line` 整数（`-1` 禁用）、<br>`active_high` 布尔值 |
| `sensors.env_chip`<br>`sensors.soc_chip` | hwmon 芯片选择 | hwmon 芯片名 |
| `sensors.temp_feature`<br>`sensors.hum_feature`<br>`sensors.soc_feature` | hwmon feature 选择 | hwmon feature 名 |
| `host_event_log` | 主机事件日志，设置保存后立即生效 | `enabled` 默认开启；`max_days` 为 1–3650 天（默认 30），`max_mib` 为 1–256 MiB（默认 32）。 |
| `host_metrics.transport` | [主机指标传输方式](agents/host/README.md)（设置 → 硬件，重启 XKVM 后生效） | `usb`：USB 优先，保留 TCP 回退；`tcp`：仅 TCP。默认 `usb`，仅使用 TCP 时须明确指定 `tcp`。 |
| `host_metrics.enabled`<br>`host_metrics.listen_port`<br>`vfd.enabled`<br>`vfd.device_path`<br>`vfd.theme`<br>`vfd.brightness` | 主机指标接收器与 VFD 显示支持 | 启用 VFD 或 VU 时也会运行接收器。亮度 1–240（默认 63）；<br>主题为 `numeric`、`smart_trends`、`smart_numeric`、`dense`、`triple_bar`、`cpu`、`mika` |
| `vu` | PWM VU 表 | `{enabled,dj_mode,meters:[{chip,channel,mode,source},…]}`；<br>`mode` 为 `scale_100` 或 `full_range`，`channel: -1` 禁用该路输出；<br>`source` 为 `cpu`、`ram`、`gpu`、`cpu_temp`、`gpu_temp`、`net_tx` 或 `net_rx` |
| `serial.port_path` | 串口控制台设备 | 串口设备路径；`""` 禁用串口控制台 |

VU 表可在硬件设置中分别选择两路的数据源、PWM 芯片、通道和显示模式，更改即时生效。数据源支持 CPU／内存／GPU 占用率、CPU／GPU 温度和网络 TX／RX。占用率按实际 0～100%、温度按 0～100°C 线性映射；网络以固定 1 Gbps（125 MB/s）为满量程，采用与 VFD 趋势相同的对数映射。两路可以选择同一数据源，但不能共用 PWM 输出。

`vu.meters` 固定为两项，顺序对应表 1、表 2。每项都要填写 `source` 和 `mode`。CPU 和内存只是默认数据源。固定标定使用 1 kHz、normal 极性：`scale_100` 最大读数以 43% PWM 指向 0 dB，`full_range` 最大读数以 97% PWM 指向 +6 dB。主机指标超过 3 秒未更新或所选指标缺失时指针平滑回零；网络计数器重置后重新建立速率基线。

DJ 模式下，两只表针以半周期相位差反向摆动，完整周期为 2 秒，PWM 占空比范围为 8%～84%，开启和退出均有半秒平滑过渡。该模式不依赖主机遥测，关闭后恢复最新实时读数。

在「设置 → 硬件 → VFD 显示」拖动亮度滑条时，只有页面上的百分比随之变化。松开后保存一次，保存成功后屏幕亮度生效。点击「恢复默认」会将亮度恢复到 63。配置项 `vfd.brightness` 取值为 1–240，界面百分比按 240 为满量程计算。

VFD 主题可在硬件设置中即时切换，默认仍为八行数字 `numeric`。智能趋势 `smart_trends` 面向竖放：四组标签与图形自动选择 CPU、RAM、GPU、CPU/GPU 温度和 TX/RX；CP/RM/GP 表示占用率，TC/TG 表示温度。温度图形统一使用 0–100°C 刻度，量化为 0–5 点高度。每组保留七列一秒峰值，左旧右新；未上屏及切换其他主题期间也继续记录历史。

智能选择每秒评估一次并平滑评分，候选高出 15 分且稳定一秒后才替换，每项至少显示五秒；其余组保持位置，空闲时恢复 CPU/GPU/TX/RX。网络按固定 1 Gbps（125 MB/s）评分，图形使用对数电平。内存低于 30% 不计分，达到后按占用率归一化评分，95% 对应满分。CPU/GPU 温度关注区间为 50–95°C / 60–105°C，仅用于显示选择，不触发告警。VFD 启停、设备路径和监听端口更改仍需重启服务。

智能数字 `smart_numeric` 与智能趋势共用四项选择和标签，将每组图形替换为当前实际数值；切换两种主题不重置选择或历史。占用率与温度显示四舍五入后的整数，网络以十进制 MB/s 显示，小于 0.95 MB/s 时使用 `.0`～`.9`。每格沿用两位 3×5 字体，四舍五入后达到三位数时显示 `HI`。

原数字主题和智能数字版共用逐位纵向滚动，只滚动变化的位并直接落到目标数值。智能数字版更换指标时，标签和值同步执行约 0.19 秒的横向扫描；首次显示、进入主题和断线恢复时直接显示当前数据。

## 进程与日志

网络设置页按需读取 `wlan0`，网关、DNS 和租约详情来自 NetworkManager（`nmcli`）。网络配置交给操作系统，`.local` 主机名由 Avahi 发布。

systemd 直接管理 XKVM 主进程；主进程分别管理 Native 视频和 VFD 子进程。用 `journalctl -u xkvm -f` 查看日志。下载诊断时会附上最近的服务日志（最多 300 条、32 KiB）。

视频初始化失败和运行中退出共用 `native_max_restart_attempts` 重试上限。重试耗尽后，画面区可手动重启视频，无需重连 WebRTC；键鼠、ATX、串口和设置仍可用。HDMI 无信号不会触发重启。若显式设置了 `XKVM_DISABLE_VIDEO=1`，需移除该环境变量并重启服务才能启用视频。

## WebRTC 会话

同一时间只有一个客户端能接收视频和控制键鼠。新连接的 RPC 通道就绪后才接管；协商失败不会踢掉原来的客户端。仅信令重连时，仍可用的 WebRTC 连接会保留。当前会话断开且没有接替者时，设备停止视频采集和编码，继续监测 HDMI 信号。

Web 终端和串口控制台按需打开。在工具栏点击「串口控制台」即可选择设备、设置串口参数并打开控制台。关闭面板（包括按 Esc）会结束对应的 shell 或释放串口。

## USB 与虚拟介质

工具栏的「虚拟介质」直接列出本地镜像，支持从浏览器或桌面客户端上传。挂载后，被控电脑看到的是可移动的只读磁盘。请先卸载介质，再修改 USB 标识、设备组合或关闭 USB 模拟；挂载中的镜像也不能删除。主机主动弹出介质后，界面会同步更新。

USB 开关只解绑或绑定 XKVM 自己的 Gadget，不重置 DWC3 驱动。主机未连接或休眠不算故障。若控制器、功能链接或 HID 节点异常，XKVM 会暂停输入，按退避间隔自动检查和恢复（最长 30 秒）。挂盘时不会为了修复而强制重新枚举；必要时请先在「虚拟介质」中卸载。用户主动关闭的 USB 模拟不会被自动重新启用。

## 主机事件日志

点击主界面工具栏的「事件日志」，可在按钮下方的浮层查看时间线，不改变视频区域大小。点击浮层外部或按 Esc 可收起。点击事件可查看当时的电源指示灯、HDMI 和 USB 状态。可按类别或异常筛选，搜索已加载的记录，加载更早的事件，或将当前筛选结果导出为 JSONL。

事件由 XKVM 在设备端记录，不依赖 WebRTC 会话或主机 Agent。记录范围包括 ATX 按键请求、电源指示灯、HDMI 信号与模式、USB 状态与重配置、虚拟媒体和 XKVM 服务生命周期。不记录键鼠输入或主机遥测。指示灯状态不是操作系统状态。

在「设置 → 主机事件日志」调整开关、最长保存时间和容量。记录保存在 `$XKVM_DATA_DIR/events/`（默认 `/var/lib/xkvm/events/`）。超期记录和超出容量的最旧分段会被清理；关闭记录后，已有历史仍按这两个限制轮转。

## 演示

以下截图来自 Tauri 原生桌面界面（macOS）:

视频设置：支持 1M–20M 码率调节，自动或指定 H.264/H.265。若客户端未提供所选编码，设备会选用另一种可用编码。

视频设置中可一次应用编码格式、码率、码控、GOP、性能模式、重编码上限及 RTP 参数。切换编码格式会重连；码控、码率、GOP 或重编码上限会重启编码器。性能模式单独切换不会重启编码器。

在 Radxa ZERO 3 上，性能模式只提高 `fdf40000.rkvenc` 的最低频率，不修改调频策略或频率上限。关闭模式、信号消失、最后一个视频会话结束或服务退出时恢复原下限。如果设备不支持调频，视频仍可使用。设置页和连接统计显示实际频率及 SDK 回读的重编码上限，并非重编码实际发生次数。关闭重编码有利于减少延迟尖峰，但可能增大单帧码量。

Pacing 将超过 4 包的帧分批发出，会消耗一部分发送时间。RTP Playout Delay 仅在视频 SDP 双方协商出扩展 ID 后发送，接收端不保证采纳。在自动和指定范围之间切换会重连，避免 WebKit 在同一会话中切换渲染时间线后画面停住，或接收端继续沿用旧值。它与客户端的「低延迟缓冲」是两个独立开关。

WebUI 和 Tauri 的「连接统计」显示视频分段耗时。设备端展示最近最多 120 帧的均值和 P95（采集时间戳到送编、送编到出码、进程间传输、RTP 发送）；接收端展示采样区间内的抖动缓冲和解码均值。缺失的指标显示为 —。组帧、缓冲、解码和「首包 → 解码完成」存在重叠，不能相加作为端到端延迟。

- 设备统计还包括编码有效载荷码率、IDR 和 P 帧大小、每帧 RTP 包数及送编、出码、发送完成间隔。IDR/P 后的数字为窗口样本数，长 GOP 时可参考最近一个 IDR。RTP 发送耗时包括分包、调度和写入，不是网络传播时间。
- 会话衰减峰值按每帧 `max(上一峰值 × 0.9999, 当前帧字节数)` 更新。它是对发送端帧大小历史的模拟，不是 WebRTC 内部缓冲时长。重启编码器会刷新 120 帧窗口，重连才会重置会话峰值。用 `bb` 对比时，建议每组先重连，使用相同动画段和静止时间，每次只改一个参数。
- 「低延迟缓冲」只对当前客户端生效，默认关闭。开启后请求 0 ms，并不保证实际缓冲为零；关闭后恢复 WebView 自动策略。可在同一会话中对比实际缓冲、卡顿和丢帧。
- 「视频元素」按秒统计提交帧率和回调元数据，预计显示时间不包括 CAS 画布和物理屏幕。锐化大于 0 时，另列 CAS 实际绘制帧率、CPU 提交耗时和可用时异步采样的 GPU 耗时。关闭统计面板后停止采样。
- Linux 原生客户端需要提供 WebRTC 的 WebKitGTK；若运行环境缺少 `RTCPeerConnection`，可改用支持 WebRTC 的浏览器访问 WebUI。

<img src="images/video-demo.png" />

硬件设置：USB 设备类型、GPIO ATX 控制、机箱传感器、主机指标与 VFD 显示配置。

<img src="images/gpio-sensor-vfd-settings.png" />

传感器与主机指标：主界面可查看设备环境传感器、主机负载、温度、网络流量与运行状态。

<img src="images/sensors-demo.png" />

## 贡献

欢迎fork。

## 许可证

详情请参阅 [LICENSE](LICENSE)。
