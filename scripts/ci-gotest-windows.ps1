#Requires -Version 7
# Run the slow emu package as two disjoint test processes on the same runner.
# Each process still uses ci-gotest.ps1 for failure reporting and the retry policy.
[CmdletBinding()]
param(
    [string]$JsonDir = $env:RUNNER_TEMP,
    [string]$SummaryPath = $env:GITHUB_STEP_SUMMARY
)

$ErrorActionPreference = 'Stop'
$all = @(go list ./...)
if ($LASTEXITCODE -ne 0) { throw 'go list failed' }
$emu = 'modavd/internal/emu'
$other = @($all | Where-Object { $_ -cne $emu })
if ($all -cnotcontains $emu -or -not $other) { throw 'unexpected package list' }

# Balance the two halves using observed Windows timings. The complement also
# includes any future test, example or fuzz seed that does not match the prefix.
$pattern = '^Test[A-M]'
$groups = @(
    @{ Name = 'emu-am'; Packages = @('-run', $pattern, $emu) }
    @{ Name = 'emu-rest'; Packages = @('-skip', $pattern, $emu) }
    @{ Name = 'other'; Packages = $other }
)
$root = [IO.Directory]::CreateDirectory($JsonDir).FullName
$script = Join-Path $PSScriptRoot 'ci-gotest.ps1'
$jobs = foreach ($group in $groups) {
    $dir = Join-Path $root $group.Name
    [void][IO.Directory]::CreateDirectory($dir)
    Start-Job -Name $group.Name -WorkingDirectory $PWD.Path -ArgumentList $script,$dir,$group -ScriptBlock {
        param($entry, $dir, $group)
        $ErrorActionPreference = 'Stop'
        # Leave the OS temp volume unchanged: some NTFS tests require 8.3 names.
        & $entry -Packages $group.Packages -JsonDir $dir -SummaryPath (Join-Path $dir 'summary.md')
        if ($LASTEXITCODE -ne 0) { throw "go test failed in $($group.Name)" }
    }
}
# Wait for every result even if another group failed. Keep the original artifact
# layout and distinguish reruns in different processes.
$jobs | Receive-Job -Wait -ErrorAction Continue
if ($jobs.Count -ne $groups.Count) { throw 'Not all Go test groups started' }
$failed = @($jobs | Where-Object State -ne 'Completed')
$combined = [IO.File]::Create((Join-Path $root 'gotest.json'))
try {
    foreach ($group in $groups) {
        $dir = Join-Path $root $group.Name
        $log = Join-Path $dir 'gotest.json'
        if (Test-Path -LiteralPath $log) {
            $stream = [IO.File]::OpenRead($log)
            try { $stream.CopyTo($combined) } finally { $stream.Dispose() }
        } else {
            $failed += $group
        }
        foreach ($rerun in Get-ChildItem -LiteralPath $dir -Filter 'gotest-rerun-*.json') {
            Copy-Item -LiteralPath $rerun.FullName -Destination (Join-Path $root "gotest-$($group.Name)-$($rerun.Name)")
        }
        $summary = Join-Path $dir 'summary.md'
        if ($SummaryPath -and (Test-Path -LiteralPath $summary)) {
            "## $($group.Name)" >> $SummaryPath
            Get-Content -LiteralPath $summary >> $SummaryPath
        }
    }
} finally {
    $combined.Dispose()
}
if ($failed) { throw "Failed Go test groups: $($failed.Name -join ', ')" }
