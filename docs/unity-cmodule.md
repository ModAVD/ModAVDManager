# 实验性 Unity 原生开发测试会话
仅用于你拥有或得到应用开发者/运营者明确授权的隔离 Next Play 开发实例。不作为永久帧率配置、游戏自动解锁或正式 GUI 功能。

准备：
- 已授权的 Next KernelSU 开发 root、x86_64 Android API 37、SELinux Enforcing，实例与目标应用已启动。
- 独立审查过的 ModAVD 引擎 Unity 组件（草稿 PR ModAVD/ModAVD#794，尚未发布）目录（包括 loader.py、loader-cmodule.py、loader-cmodule.js、payload.SHA256SUMS.txt 与 x86_64 原生库）、装有官方 Frida 17.32.1 的可信 Python 虚拟环境及已解压的官方 Android x86_64 Frida server 17.32.1。Manager 固定原生库、加载器源码及已解压 server 的哈希；Python 环境由操作者信任，加载器检查 Frida 版本，不校验本机 Python 安装。仅 Windows x64，不自动下载。
- 精确的单 APK SHA-256、包名、可调试自有应用的帧边界导出函数。遇到应用保护、不支持的运行时、访问拒绝或进程异常退出就停止，不重试或绕过限制。

示例（替换为实际授权应用与可信依赖的绝对路径）：

    modavd unity-refresh <instance> apply --yes --authorized-app --python <absolute-venv-python> --loader-dir <absolute-engine-component> --native-library <absolute-x86_64-so> --frida-server <absolute-server> --package <package> --apk-sha256 <digest> --fps 240 --seconds 15 --owned-boundary-module <owned-library.so> --owned-boundary-symbol <owned-frame-export>

对于明确授权、可丢弃且无自有帧边界回调的开发测试，另可显式指定 --experimental-async-unity-main --activity <exact-foreground-activity>（最多 30 秒，不能同时填写帧边界选项）。由于没有可靠的 Player Loop 同步点，可能死锁或崩溃；非默认，不承诺游戏兼容，不得用于受保护应用。

Manager 核实实例专用 ADB、Guest 启动身份、依赖哈希、已安装应用和回环调试器归属，临时启动带认证的官方 Frida server，分配禁止重绑的私有 ADB 转发并调用已审查的原生 CModule 加载器。不挂载 /system，不修改 APK、不启用 root、不安装模块、不自动附加。时长为目标驻留时间，RPC/连接失败时不保证实际修改时长；取消为协作式（修改前检查，驻留中恢复）。Guest 看门狗只限制调试传输，不保证应用目标自动恢复；Manager 结束时只清理自己创建的转发、文件及进程。若连接中断或宿主进程被强制中止，ADB 转发可能留存直到经相同私有连接移除，应用原值恢复也不一定成功，应正常重启该测试应用。Guest 看门狗到期后清理自有文件。Guest 必须具备所请求的实际显示刷新率；Manager #582 是独立的系统调度改进，不包含在本运行时功能中。成功回执仅描述目标帧率设置及清理，不等于实测渲染 FPS。本版本尚未进行 Manager 端到端实机验证。
