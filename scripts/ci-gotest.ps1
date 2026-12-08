#Requires -Version 7
<#
.SYNOPSIS
  Runs `go test -json` for CI, reruns failed tests once, and writes a timing summary.

.DESCRIPTION
  - The log shows what `go test` prints: one `ok` line per passing package and the full output of every failing test.
  - Tests that failed are rerun once (`go test -count=1 -run '^(A|B)$' <package>`). A rerun that passes gives a
    `::warning::` and a step-summary entry and the step succeeds; a rerun that fails fails the step.
  - Never rerun (the step fails at once): tests named in -NoRetry (suspected product races), build failures, panics,
    timeouts, and a package that fails without naming a failed test.
  - The raw `-json` stream of both runs is kept in -JsonDir for the artifact; the step summary lists the slowest tests
    of -SlowPackage and the slowest packages.
#>
[CmdletBinding()]
param(
    [string[]]$Packages = @('./...'),
    [string]$JsonDir = $(if ($env:RUNNER_TEMP) { $env:RUNNER_TEMP } else { [IO.Path]::GetTempPath() }),
    [string]$SummaryPath = $env:GITHUB_STEP_SUMMARY,
    # Top-level test names that are never rerun: #403 marks them "check whether this is a product race first".
    [string[]]$NoRetry = @('TestServerStartsAndScriptServer', 'TestStopKillsQemuLaunchedDuringWait', 'TestImageGatesSurviveDirectorySwapAndRecovery'),
    [string]$SlowPackage = 'internal/emu',
    [int]$Top = 20
)

$ErrorActionPreference = 'Continue'
$utf8 = [Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding = $utf8
$OutputEncoding = $utf8
[Threading.Thread]::CurrentThread.CurrentCulture = [Globalization.CultureInfo]::InvariantCulture

# Runs `go test -json @GoArgs` and returns what happened. Output is printed as it would be without -json.
function Invoke-GoTestJson {
    param([string[]]$GoArgs, [string]$JsonFile)

    $st = @{
        PkgOut   = @{}                                  # package -> package-level output lines
        TestOut  = @{}                                  # "pkg|test" -> output lines
        Running  = @{}                                  # package -> HashSet of tests started and not finished
        Failed   = [Collections.Generic.List[object]]::new()      # @{ Pkg; Test } in the order they failed
        PkgFail  = [Collections.Generic.List[string]]::new()      # packages that failed in a way that is never rerun
        Times    = [Collections.Generic.List[object]]::new()      # @{ Pkg; Test; Elapsed }
        PkgTimes = [Collections.Generic.List[object]]::new()
        NonJson  = 0
    }
    $writer = [IO.StreamWriter]::new($JsonFile, $false, $utf8)
    try {
        & go test -json @GoArgs 2>&1 | ForEach-Object {
            $text = if ($_ -is [Management.Automation.ErrorRecord]) { $_.ToString() } else { [string]$_ }
            $writer.WriteLine($text)
            $e = $null
            if ($text.StartsWith('{')) { try { $e = ConvertFrom-Json -InputObject $text -AsHashtable -ErrorAction Stop } catch { $e = $null } }
            if (-not $e -or -not $e.ContainsKey('Action')) {
                # not a test event (go command message, stderr): show it as it is
                $st.NonJson++
                Write-Host $text
                return
            }
            $pkg = [string]$e['Package']
            $test = [string]$e['Test']
            $key = "$pkg|$test"
            switch ($e['Action']) {
                'build-output' { Write-Host -NoNewline ([string]$e['Output']) }
                'build-fail' { }
                'run' { if (-not $st.Running.ContainsKey($pkg)) { $st.Running[$pkg] = [Collections.Generic.HashSet[string]]::new() }; [void]$st.Running[$pkg].Add($test) }
                'output' {
                    if ($test) {
                        if (-not $st.TestOut.ContainsKey($key)) { $st.TestOut[$key] = [Collections.Generic.List[string]]::new() }
                        $st.TestOut[$key].Add([string]$e['Output'])
                    } else {
                        if (-not $st.PkgOut.ContainsKey($pkg)) { $st.PkgOut[$pkg] = [Collections.Generic.List[string]]::new() }
                        $st.PkgOut[$pkg].Add([string]$e['Output'])
                    }
                }
                { $_ -in 'pass', 'skip', 'fail' } {
                    $action = $e['Action']
                    $elapsed = if ($e.ContainsKey('Elapsed')) { [double]$e['Elapsed'] } else { 0.0 }
                    if ($test) {
                        if ($st.Running.ContainsKey($pkg)) { [void]$st.Running[$pkg].Remove($test) }
                        if ($action -ne 'fail') { $st.TestOut.Remove($key) }
                        if ($action -eq 'fail') { $st.Failed.Add([pscustomobject]@{ Pkg = $pkg; Test = $test }) }
                        $st.Times.Add([pscustomobject]@{ Pkg = $pkg; Test = $test; Elapsed = $elapsed })
                        return
                    }
                    # package result
                    $st.PkgTimes.Add([pscustomobject]@{ Pkg = $pkg; Elapsed = $elapsed })
                    $pkgLines = if ($st.PkgOut.ContainsKey($pkg)) { @($st.PkgOut[$pkg]) } else { @() }
                    if ($action -ne 'fail') {
                        foreach ($l in $pkgLines) { if ($l -match '^(ok|\?)\s') { Write-Host -NoNewline $l } }
                        return
                    }
                    $mine = @($st.Failed | Where-Object { $_.Pkg -eq $pkg })
                    foreach ($t in $mine) {
                        $k = "$pkg|$($t.Test)"
                        if ($st.TestOut.ContainsKey($k)) { Write-Host -NoNewline (($st.TestOut[$k]) -join '') }
                    }
                    $pkgText = $pkgLines -join ''
                    Write-Host -NoNewline $pkgText
                    $unfinished = $st.Running.ContainsKey($pkg) -and $st.Running[$pkg].Count -gt 0
                    if ($e.ContainsKey('FailedBuild') -or $unfinished -or $mine.Count -eq 0 -or $pkgText -match 'panic: |test timed out|fatal error: |\[build failed\]|\[setup failed\]') {
                        $st.PkgFail.Add($pkg)
                    }
                }
            }
        }
        $st.ExitCode = $LASTEXITCODE
    } finally {
        $writer.Dispose()
    }
    $st
}

function Add-Summary([string]$Text) {
    if ($SummaryPath) { Add-Content -LiteralPath $SummaryPath -Value $Text -Encoding utf8 }
}

function Get-TopLevel([string]$Name) { ($Name -split '/', 2)[0] }

New-Item -ItemType Directory -Force -Path $JsonDir | Out-Null
$firstJson = Join-Path $JsonDir 'gotest.json'
$rerunJson = Join-Path $JsonDir 'gotest-rerun.json'

$first = Invoke-GoTestJson -GoArgs $Packages -JsonFile $firstJson
Write-Host "go test exit code $($first.ExitCode); $($first.Failed.Count) failed tests, $($first.PkgFail.Count) packages failed as a whole"

# ---- timing summary
$sb = [Text.StringBuilder]::new()
[void]$sb.AppendLine('### go test timing')
$slow = @($first.Times | Where-Object { $_.Pkg -like "*/$SlowPackage" -and $_.Test -and -not $_.Test.Contains('/') } | Sort-Object Elapsed -Descending | Select-Object -First $Top)
if ($slow) {
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine("Slowest $($slow.Count) top-level tests in ``$SlowPackage`` (subtests are included in their parent):")
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('| Test | Seconds |')
    [void]$sb.AppendLine('|---|---|')
    foreach ($t in $slow) { [void]$sb.AppendLine(('| `{0}` | {1:N2} |' -f $t.Test, $t.Elapsed)) }
}
$slowPk = @($first.PkgTimes | Sort-Object Elapsed -Descending | Select-Object -First 10)
if ($slowPk) {
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('Slowest packages (packages run in parallel):')
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('| Package | Seconds |')
    [void]$sb.AppendLine('|---|---|')
    foreach ($p in $slowPk) { [void]$sb.AppendLine(('| `{0}` | {1:N1} |' -f $p.Pkg, $p.Elapsed)) }
}
Add-Summary $sb.ToString()

if ($first.ExitCode -eq 0 -and $first.Failed.Count -eq 0 -and $first.PkgFail.Count -eq 0) { exit 0 }

# ---- failures that are never rerun
if ($first.PkgFail.Count -gt 0 -or $first.Failed.Count -eq 0) {
    $why = if ($first.PkgFail.Count -gt 0) { "build failure, panic, timeout or a package that failed without a failed test: $(($first.PkgFail | Select-Object -Unique) -join ', ')" } else { "go test exited $($first.ExitCode) without a failed test" }
    Write-Host "::error::go test failed and is not rerun ($why)"
    Add-Summary "### go test failed`n`nNot rerun: $why"
    exit 1
}

$byPkg = [ordered]@{}
$blocked = [Collections.Generic.List[string]]::new()
foreach ($f in $first.Failed) {
    $topName = Get-TopLevel $f.Test
    if ($NoRetry -contains $topName) {
        $label = "$($f.Pkg) $topName"
        if (-not $blocked.Contains($label)) { $blocked.Add($label) }
        continue
    }
    if (-not $byPkg.Contains($f.Pkg)) { $byPkg[$f.Pkg] = [Collections.Generic.List[string]]::new() }
    if (-not $byPkg[$f.Pkg].Contains($topName)) { $byPkg[$f.Pkg].Add($topName) }
}

$flaky = [Collections.Generic.List[string]]::new()
$stillFailing = [Collections.Generic.List[string]]::new()
$n = 0
foreach ($pkg in $byPkg.Keys) {
    $names = @($byPkg[$pkg])
    $pattern = '^(' + (($names | ForEach-Object { [regex]::Escape($_) }) -join '|') + ')$'
    Write-Host "--- rerun once: $pkg $($names -join ' ')"
    $n++
    $re = Invoke-GoTestJson -GoArgs @('-count=1', '-run', $pattern, $pkg) -JsonFile ($rerunJson -replace '\.json$', "-$n.json")
    $failedAgain = @($re.Failed | ForEach-Object { Get-TopLevel $_.Test } | Select-Object -Unique)
    $broken = $re.PkgFail.Count -gt 0 -or $re.ExitCode -ne 0
    foreach ($name in $names) {
        if ($broken -or $failedAgain -contains $name) { $stillFailing.Add("$pkg $name") } else { $flaky.Add("$pkg $name") }
    }
    if ($re.Failed.Count -gt 0 -or $re.PkgFail.Count -gt 0 -or $re.ExitCode -ne 0) {
        Write-Host "::error::rerun of $pkg still fails: $($names -join ', ')"
    }
}

foreach ($label in $flaky) { Write-Host "::warning title=Flaky test::$label failed the first run and passed on rerun" }
foreach ($label in $blocked) { Write-Host "::error title=Test failed::$label failed (not rerun: listed as a suspected product race)" }
foreach ($label in $stillFailing) { Write-Host "::error title=Test failed::$label failed twice" }

$out = [Text.StringBuilder]::new()
if ($flaky.Count -gt 0) {
    [void]$out.AppendLine('### Flaky tests (failed the first run, passed on rerun)')
    [void]$out.AppendLine('')
    foreach ($label in $flaky) { [void]$out.AppendLine("- ``$label``") }
    [void]$out.AppendLine('')
}
if ($blocked.Count -gt 0 -or $stillFailing.Count -gt 0) {
    [void]$out.AppendLine('### Failed tests')
    [void]$out.AppendLine('')
    foreach ($label in $blocked) { [void]$out.AppendLine("- ``$label`` (not rerun: suspected product race, see ModAVD/ModAVD#403)") }
    foreach ($label in $stillFailing) { [void]$out.AppendLine("- ``$label`` (failed twice)") }
}
Add-Summary $out.ToString()

if ($blocked.Count -gt 0 -or $stillFailing.Count -gt 0) { exit 1 }
exit 0
