// Standalone tests for the component policy and lifecycle. Unity APIs are
// minimal test doubles; actual Android Unity rendering needs a Unity project.
using System;
using System.Reflection;

namespace UnityEngine
{
    public class MonoBehaviour { public bool isActiveAndEnabled = true; }
    public sealed class DisallowMultipleComponent : Attribute {}
    public enum RuntimePlatform { Android, WindowsPlayer }
    public static class Application
    {
        public static RuntimePlatform platform;
        public static int targetFrameRate;
    }
    public struct RefreshRate { public double value; }
    public struct Resolution
    {
        public int refreshRate;
        public RefreshRate refreshRateRatio;
    }
    public static class Screen { public static Resolution currentResolution; }
}

class Test
{
    static void Check(bool ok, string message)
    {
        if (!ok) throw new Exception(message);
    }
    static void Mode(double hz)
    {
        UnityEngine.Screen.currentResolution = new UnityEngine.Resolution {
            refreshRate = (int)Math.Round(hz),
            refreshRateRatio = new UnityEngine.RefreshRate { value = hz }
        };
    }
    static void Target(double hz, int cap, int want)
    {
        int n;
        Check(ModAVDHighRefresh.TryChooseTarget(hz, cap, out n) && n == want,
              "target " + hz + " / " + cap + " != " + want);
    }
    static void Main()
    {
        Target(240, 240, 240);
        Target(240, 120, 120);
        Target(240, 60, 60);
        Target(144, 120, 72);
        Target(300, 240, 150);
        Target(239.76, 240, 240);
        Target(240.00005, 240, 240);
        Target(300.00003, 300, 300);
        Target(60.00001, 60, 60);
        Target(239.99995, 240, 240);
        Target(59.94, 240, 60);
        int x;
        Check(!ModAVDHighRefresh.TryChooseTarget(0, 240, out x), "invalid display");
        Check(!ModAVDHighRefresh.TryChooseTarget(double.NaN, 240, out x), "NaN");
        Check(!ModAVDHighRefresh.TryChooseTarget(double.PositiveInfinity, 240, out x), "infinity");
        Check(!ModAVDHighRefresh.TryChooseTarget(240, 0, out x), "invalid cap");
        UnityEngine.Application.platform = UnityEngine.RuntimePlatform.Android;
        UnityEngine.Application.targetFrameRate = 60;
        Mode(240);
        var a = new ModAVDHighRefresh();
        var b = new ModAVDHighRefresh();
        Check(UnityEngine.Application.targetFrameRate == 60, "not opt-in");
        Check(a.TryEnableNativeRate(240) && UnityEngine.Application.targetFrameRate == 240, "enable");
        Check(!b.TryEnableNativeRate(120), "another owner");
        Mode(120);
        Check(a.RefreshNativeRate() && UnityEngine.Application.targetFrameRate == 120, "display change");
        a.DisableNativeRate();
        Check(UnityEngine.Application.targetFrameRate == 60, "restore original");

        Mode(240);
        Check(a.TryEnableNativeRate(240), "re-enable");
        UnityEngine.Application.targetFrameRate = 30;
        Check(!a.RefreshNativeRate() && UnityEngine.Application.targetFrameRate == 30, "preserve newer app cap");
        a.DisableNativeRate();
        Check(UnityEngine.Application.targetFrameRate == 30, "do not restore after ownership ends");

        Check(a.TryEnableNativeRate(120), "re-enable at 120");
        UnityEngine.Application.targetFrameRate = 60;
        Check(a.TryEnableNativeRate(240), "new explicit opt-in");
        typeof(ModAVDHighRefresh).GetMethod("OnDisable",
            BindingFlags.Instance | BindingFlags.NonPublic).Invoke(a, null);
        Check(UnityEngine.Application.targetFrameRate == 60, "on-disable restores newer prior value");

        UnityEngine.Application.platform = UnityEngine.RuntimePlatform.WindowsPlayer;
        Check(!a.TryEnableNativeRate(240), "Android only");
        UnityEngine.Application.platform = UnityEngine.RuntimePlatform.Android;
        a.isActiveAndEnabled = false;
        Check(!a.TryEnableNativeRate(240), "inactive component");
        Console.WriteLine("Unity compatibility policy/lifecycle tests passed (stubbed Unity API).");
    }
}
