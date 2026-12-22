# Unity 运行时帧率实验（仅 QA8）

此目录是手动调用的实验验证代码，**不是生产游戏解锁功能**。管理器、Flutter UI、启动守护程序及 CI 均不会自动执行。仅对明确授权的一次性 `HighFPS-QA` 实例运行，不修改 APK、不设置 root、不关闭安全机制、不挂钩引擎代码或规避保护。已知安全模块名称检查不是完整的安全检测；遇到游戏保护或调试拒绝即停止，不隐藏调试器、不更改安全设置。

适配器通过公开的 Frida API 和 IL2CPP 导出解析器定位 Unity 的帧率 getter/setter，校验地址处于 Unity 可执行映射内，在 UnityMain 线程请求 240FPS，读取验证并恢复原值。Frida 的 `Process.runOnThread()` 可能打断不可重入的代码，因此只适用于一次性测试，不是稳定的生产接口。若发生崩溃、超时或恢复未验证，应停止本测试游戏和测试实例，不持续尝试附加。

## 实测（仅初始协议界面，未登录）

原版碧蓝航线 9.8.3，包名 `com.bilibili.azurlane`，APK SHA-256 为 `0530e2188fba8402fd912333245e7f6507d413c47e1ea5df06e2161ad33a7e5e`。Android 活跃渲染刷新率为 240.00005Hz，同一进程内三次约四秒的真实渲染追踪如下：

| 引擎目标 | EGL 提交/s | Vulkan 提交/s | 合成呈现/s |
|---:|---:|---:|---:|
| 30（初始） | 29.84 | 29.84 | 30.09 |
| 240（调整） | 195.25 | 195.24 | 194.81 |
| 30（恢复） | 29.59 | 29.60 | 29.84 |

这证明初始界面的应用实际图形提交增加，而非宿主插帧或 FPS 计数器被修改。尚未验证每帧内容是否不同、游戏战斗场景、模拟逻辑更新频率、登录后兼容性或稳定 240FPS；不能视为正式游戏解锁功能。仓库不含游戏 APK、原始追踪、Frida 二进制或用户凭据。

## 手动运行与依赖

详见 [英文完整说明](README.en.md)。只使用 Windows x64、官方 Frida 17.32.1 的哈希锁定依赖和对应 Android x86_64 服务端。由 QA 操作员确认一次性实例 `mas_8`（显示名称 `HighFPS-QA`）、Next/API37/240Hz、独立 ADB 端口 20050、序列 `emulator-20080`、现有授权 root、SELinux Enforcing、原始 APK 及协议初始界面。在专用虚拟环境中以 `pip install --require-hashes --no-deps -r requirements.txt` 安装依赖。操作员另外手动通过标准流程启动官方服务端（仅 QA 客体回环地址 27042）和该实例专属端口转发；脚本不安装或启动服务端。

```powershell
& <dedicated-venv>\Scripts\python.exe -B run_game_qa.py --qa8-approved --qa-root <ModAVD-root> --out-dir <QA-output-dir> --forwarded-port <port>
```

测试后必须清理 QA 专属转发、停止并移除临时服务端以及停止 QA 实例，其他实例不动。独立源码接入方案见 [高刷新应用说明](../../../docs/high-refresh-apps.md)。离线测试（不访问模拟器）：

```powershell
python -B -m unittest -v test_run_game_qa.py
node test_adapter.cjs
```
