# High-refresh Android apps

Next Play's target refresh rate describes the emulated display, not the speed of
a game loop. For a rate above 60 Hz, the manager sets Android's minimum and peak
refresh preferences with a reversible backup, then requests no content-rate
switching for the current boot. That lets Android schedule the selected virtual
display cadence without an app-requested divisor. These are stock Android
display settings; no app or game code is modified. Thermal, power and rendering
limits may still constrain performance. A guest-only Android reboot resets the
runtime switching policy; a subsequent manager start/adoption of the rebooted
instance reapplies it. This patch does not add a continuous guest watcher.

An application must independently choose a high frame target. For a Unity
Android project **you own**, copy the example
[ModAVDHighRefresh.cs](examples/unity/ModAVDHighRefresh.cs) into Assets and add it
to an active GameObject. In the game's frame-rate settings flow, invoke
`component.TryEnableNativeRate(playerMaximumTarget)` when the player chooses
high refresh (for example, passing 240). Call `component.DisableNativeRate()`
when they switch the feature off. The component also releases the setting on
disable and refreshes after focus regain; the game can explicitly call
`component.RefreshNativeRate()` after a display-mode change. If the app selects
another target while enabled, the component relinquishes ownership. The
example uses Unity's documented API and sets the selected target, not measured
FPS. The independent policy/lifecycle test uses stubbed Unity APIs; an Android
Unity build has not been verified here. Run `scripts/test-unity-refresh.ps1`
from the repository with PowerShell to check the standalone policy and lifecycle. On Android, `QualitySettings.vSyncCount` is not the frame-target control.
For a fixed target setting instead of native display matching, use the game's
normal `Application.targetFrameRate` policy.

Measure independent application buffer submissions and display presents over
several seconds. Neither the display's configured refresh rate, the target
chosen by this component, nor callback or compositor cadence alone proves
that every frame was independently rendered by the game.

This example is source integration, not an unlock for an unmodified third-party
APK. No Unity build is bundled.

References:
- [Unity Application.targetFrameRate](https://docs.unity3d.com/ScriptReference/Application-targetFrameRate.html)
- [AOSP DisplayModeDirector](https://android.googlesource.com/platform/frameworks/base/+/refs/heads/android17-release/services/core/java/com/android/server/display/mode/DisplayModeDirector.java)
