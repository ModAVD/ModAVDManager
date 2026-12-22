using System;
using UnityEngine;

// Optional, explicit source integration. Add the component to an active object
// and connect the application's own player preference to TryEnable/Disable.
// No game-independent injection, device spoofing, or continuous forcing.
[DisallowMultipleComponent]
public sealed class ModAVDHighRefresh : MonoBehaviour
{
    private static ModAVDHighRefresh owner;
    private bool ownsTarget;
    private int previousTarget;
    private int appliedTarget;
    private int maximumTarget;

    // One active owner at a time, Android only, and only on a deliberate opt-in.
    // A smaller player-selected ceiling is respected when choosing divisors.
    public bool TryEnableNativeRate(int playerMaximumTarget)
    {
        if (!isActiveAndEnabled || Application.platform != RuntimePlatform.Android ||
            (owner != null && owner != this))
            return false;

        int target;
        if (!TryChooseTarget(CurrentHz(), playerMaximumTarget, out target))
            return false;

        // Explicitly enabling again is a new opt-in. Save a more recent choice
        // made by the app before this new request, not a stale earlier target.
        if (!ownsTarget || Application.targetFrameRate != appliedTarget)
            previousTarget = Application.targetFrameRate;

        owner = this;
        ownsTarget = true;
        maximumTarget = playerMaximumTarget;
        Apply(target);
        return true;
    }

    // The application's display-change handling may call this as well.
    // Never fight a newer cap selected by the game.
    public bool RefreshNativeRate()
    {
        if (!ownsTarget || owner != this)
            return false;
        if (Application.targetFrameRate != appliedTarget)
        {
            Release();
            return false;
        }

        int target;
        if (!TryChooseTarget(CurrentHz(), maximumTarget, out target))
            return false;
        Apply(target);
        return true;
    }

    // Restore only if this component still owns the value being restored.
    public void DisableNativeRate()
    {
        if (!ownsTarget)
            return;
        if (owner == this && Application.targetFrameRate == appliedTarget)
            Application.targetFrameRate = previousTarget;
        Release();
    }

    private void OnApplicationFocus(bool focused)
    {
        if (focused)
            RefreshNativeRate();
    }

    private void OnDisable()
    {
        DisableNativeRate();
    }

    private void Apply(int target)
    {
        Application.targetFrameRate = target;
        appliedTarget = target;
    }

    private void Release()
    {
        if (owner == this)
            owner = null;
        ownsTarget = false;
    }

    private static double CurrentHz()
    {
#if UNITY_2022_2_OR_NEWER
        return Screen.currentResolution.refreshRateRatio.value;
#else
        return Screen.currentResolution.refreshRate;
#endif
    }

    // Unity accepts integer targets and selects a display-rate divisor on
    // Android. A fractional mode such as 239.76Hz needs an integer request
    // of 240, not 239, to avoid a needless extra divisor.
    public static bool TryChooseTarget(double displayHz, int playerCap, out int target)
    {
        target = 0;
        if (double.IsNaN(displayHz) || double.IsInfinity(displayHz) ||
            displayHz < 1 || displayHz > int.MaxValue - 1 || playerCap < 1)
            return false;

        // Virtual displays may report e.g. 240.00005Hz. Do not mistake
        // tiny float error for a mode that needs an additional divisor.
        double nominalHz = Math.Round(displayHz);
        if (Math.Abs(displayHz - nominalHz) < 0.001)
            displayHz = nominalHz;

        double divisor = Math.Max(1, Math.Ceiling(displayHz / playerCap));
        target = Math.Min(playerCap, (int)Math.Ceiling(displayHz / divisor));
        return target > 0;
    }
}
