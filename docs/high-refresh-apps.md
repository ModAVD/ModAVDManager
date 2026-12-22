# Android 应用高刷新率

Next Play 的目标刷新率描述的是模拟显示器，而不是游戏循环的执行速度。高于
60 Hz 时管理器备份并设置 Android 的最低、最高刷新率，然后为本次开机关闭内容
刷新率切换，使 Android 可以按选择的虚拟显示器刷新率调度，而不采用应用请求的
刷新率分频。这些都是 Android 原生显示设置，不修改应用或游戏代码。温控、低功耗和
实际渲染负载仍可能限制性能。仅重启 Android 客体会重置运行时切换策略，管理器之后
重新启动或接管已经重启的实例时会重新应用；本改动没有添加持续运行的客体监控。

应用必须独立选择高帧率目标。对于**自己开发的 Unity Android 项目**，可将
[ModAVDHighRefresh.cs](examples/unity/ModAVDHighRefresh.cs) 复制到 Assets 并添加到激活的 GameObject。在游戏自己的帧率设置流程中，用户主动开启
高刷新率时调用 `component.TryEnableNativeRate(playerMaximumTarget)`，例如传入
240。关闭功能时调用 `component.DisableNativeRate()`，组件自身禁用时也会释放
帧率设置。应用恢复焦点会重新协商刷新率，游戏也可在显示模式变化后主动调用
`component.RefreshNativeRate()`。若游戏另行设置新帧率，组件会放弃控制权。
示例使用 Unity 官方 API，设置的是目标帧率，不是实测 FPS。独立的策略和生命周期
测试使用模拟的 Unity API，本机尚未验证 Android Unity 构建。可从仓库使用
PowerShell 运行 `scripts/test-unity-refresh.ps1` 进行独立测试。在 Android 中，`QualitySettings.vSyncCount` 不负责控制目标帧率。
如果需要固定帧率而不是匹配显示器，仍应由游戏自己的
`Application.targetFrameRate` 设置流程处理。

验证时应连续数秒测量应用本身提交的新帧及显示提交。显示器配置值、函数返回的
目标帧率、回调频率或者合成器频率中的任一指标，均不能单独证明游戏画面真实逐帧渲染。

本示例仅适用于应用源码接入，不解锁未修改的第三方 APK；没有内置 Unity 构建产物。

参考：
- [Unity Application.targetFrameRate](https://docs.unity3d.com/ScriptReference/Application-targetFrameRate.html)
- [AOSP DisplayModeDirector](https://android.googlesource.com/platform/frameworks/base/+/refs/heads/android17-release/services/core/java/com/android/server/display/mode/DisplayModeDirector.java)
