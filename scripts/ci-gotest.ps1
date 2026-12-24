#Requires -Version 7
<#
.SYNOPSIS
  Runs `go test -json` for CI, reruns failed tests once, and writes a timing summary.

.DESCRIPTION
  - The log shows what `go test` prints: one `ok` line per passing package and the full output of every failing test.
  - Tests that failed are rerun once (`go test -count=1 -run '^(A|B)$' <package>`) to collect evidence. Whether the
    step may turn green is decided by -AllowlistPath (scripts/ci-retry-allowlist.txt):
      * a test on the allowlist that fails the first run and passes the rerun gives a `::warning::` and a step-summary
        entry, and does not fail the step;
      * a test that is not on the allowlist is rerun too, and the summary says whether it passed or failed the
        rerun, but the step fails either way (a human decides whether to add it to the allowlist);
      * a test marked `!` in the file is never rerun and always fails the step (suspected product race);
      * build failures, panics, timeouts and a package that fails without naming a failed test are never rerun.
    Subtests are matched by their top-level test name.
  - The raw `-json` stream of both runs is kept in -JsonDir for the artifact; the step summary lists the slowest tests
    of -SlowPackage and the slowest packages.
  - With -ParallelEmu, run the Windows suite in three processes. Only the first runs are parallel. The parent
    applies the same retry policy and writes one summary, keeping each process's JSON stream separate.
#>
[CmdletBinding()]
param(
    [string[]]$Packages = @('./...'),
    [string]$Timeout = '15m',
    [string]$JsonDir = $(if ($env:RUNNER_TEMP) { $env:RUNNER_TEMP } else { [IO.Path]::GetTempPath() }),
    [string]$SummaryPath = $env:GITHUB_STEP_SUMMARY,
    [string]$AllowlistPath = (Join-Path $PSScriptRoot 'ci-retry-allowlist.txt'),
    [string]$SlowPackage = 'internal/emu',
    [int]$Top = 20,
    [switch]$ParallelEmu,
    [Parameter(DontShow)][ValidateSet('emu-1', 'emu-2', 'other')][string]$Group
)

$ErrorActionPreference = 'Continue'
$PSNativeCommandUseErrorActionPreference = $false
$utf8 = [Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding = $utf8
$OutputEncoding = $utf8
[Threading.Thread]::CurrentThread.CurrentCulture = [Globalization.CultureInfo]::InvariantCulture

# Runs `go test -json @GoArgs` and returns what happened. Output is printed as it would be without -json.
function Invoke-GoTestJson {
    param([string[]]$GoArgs, [string]$JsonFile)

    # One line can span several Go Output events. Keep its tail local to this process.
    $pending = [Text.StringBuilder]::new()
    function Write-GoOutput([string]$Text) {
        if (!$Group) { Write-Host -NoNewline $Text; return }
        $end = $Text.LastIndexOf("`n") + 1
        if ($end) {
            $lines = $pending.Append($Text, 0, $end).ToString()
            [void]$pending.Clear()
            Write-Host -NoNewline ($lines -replace '(?m)^(?=[^\r\n])', "[$Group] ")
        }
        [void]$pending.Append($Text, $end, $Text.Length - $end)
    }

    $st = @{
        PkgOut   = @{}                                  # package -> package-level output lines
        TestOut  = @{}                                  # "pkg|test" -> output lines
        Running  = @{}                                  # package -> HashSet of tests started and not finished
        Started  = @{}                                  # top-level test -> wall clock at the run event
        Failed   = [Collections.Generic.List[object]]::new()      # @{ Pkg; Test } in the order they failed
        PkgFail  = [Collections.Generic.List[string]]::new()      # packages that failed in a way that is never rerun
        Times    = [Collections.Generic.List[object]]::new()      # @{ Pkg; Test; Elapsed }
        PkgTimes = [Collections.Generic.List[object]]::new()
        NonJson  = 0
    }
    $writer = [IO.StreamWriter]::new($JsonFile, $false, $utf8)
    $writer.NewLine = "`n"
    try {
        & go test -json @GoArgs 2>&1 | ForEach-Object {
            $text = if ($_ -is [Management.Automation.ErrorRecord]) { $_.ToString() } else { [string]$_ }
            $writer.WriteLine($text)
            $e = $null
            if ($text.StartsWith('{')) { try { $e = ConvertFrom-Json -InputObject $text -AsHashtable -ErrorAction Stop } catch { $e = $null } }
            if (-not $e -or -not $e.ContainsKey('Action')) {
                # not a test event (go command message, stderr): show it as it is
                $st.NonJson++
                Write-GoOutput "$text`n"
                return
            }
            $pkg = [string]$e['Package']
            $test = [string]$e['Test']
            $key = "$pkg|$test"
            switch ($e['Action']) {
                'build-output' { Write-GoOutput ([string]$e['Output']) }
                'build-fail' { }
                'run' {
                    if (-not $st.Running.ContainsKey($pkg)) { $st.Running[$pkg] = [Collections.Generic.HashSet[string]]::new() }
                    [void]$st.Running[$pkg].Add($test)
                    if ($e.Time -and -not $test.Contains('/')) { $st.Started[$key] = [datetimeoffset]$e.Time }
                }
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
                        # Go's parent Elapsed excludes time spent waiting for t.Parallel children.
                        if ($e.Time -and $st.Started.ContainsKey($key)) {
                            $elapsed = ([datetimeoffset]$e.Time - $st.Started[$key]).TotalSeconds
                            $st.Started.Remove($key)
                        }
                        if ($st.Running.ContainsKey($pkg)) { [void]$st.Running[$pkg].Remove($test) }
                        if ($action -ne 'fail') { $st.TestOut.Remove($key) }
                        if ($action -eq 'fail') { $st.Failed.Add([pscustomobject]@{ Pkg = $pkg; Test = $test }) }
                        $st.Times.Add([pscustomobject]@{ Pkg = $pkg; Test = $test; Elapsed = $elapsed })
                        return
                    }
                    # package result
                    $st.PkgTimes.Add([pscustomobject]@{ Pkg = $pkg; Elapsed = $elapsed })
                    $pkgLines = if ($st.PkgOut.ContainsKey($pkg)) { @($st.PkgOut[$pkg]) } else { @() }
                    $pkgText = $pkgLines -join ''
                    if ($action -ne 'fail') {
                        foreach ($l in ($pkgText -split '(?<=\n)')) { if ($l -match '^(ok|\?)\s') { Write-GoOutput $l } }
                        return
                    }
                    $mine = @($st.Failed | Where-Object { $_.Pkg -eq $pkg })
                    foreach ($t in $mine) {
                        $k = "$pkg|$($t.Test)"
                        if ($st.TestOut.ContainsKey($k)) { Write-GoOutput (($st.TestOut[$k]) -join '') }
                    }
                    Write-GoOutput $pkgText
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
        if ($pending.Length) { Write-GoOutput "`n" }
    }
    $st
}

function Add-Summary([string]$Text) {
    if ($SummaryPath) { [IO.File]::AppendAllText($SummaryPath, $Text.Replace("`r`n", "`n") + "`n", $utf8) }
}

function Get-TopLevel([string]$Name) { ($Name -split '/', 2)[0] }

# One entry per line: [!][<package path suffix> ]<TestName>  with `#` comments (see the header of the file).
function Read-Allowlist([string]$Path) {
    $entries = [Collections.Generic.List[object]]::new()
    if (-not (Test-Path -LiteralPath $Path)) { throw "allowlist $Path not found" }
    foreach ($line in [IO.File]::ReadAllLines($Path)) {
        $text = ($line -replace '#.*$', '').Trim()
        if (-not $text) { continue }
        $never = $text.StartsWith('!')
        if ($never) { $text = $text.Substring(1).Trim() }
        $parts = @($text -split '\s+')
        $name = $parts[-1]
        $pkgSuffix = if ($parts.Count -gt 1) { $parts[0] } else { '' }
        $entries.Add([pscustomobject]@{ Never = $never; Pkg = $pkgSuffix; Name = $name })
    }
    , $entries
}
function Find-Entry($Entries, [string]$Pkg, [string]$Name, [bool]$Never) {
    @($Entries | Where-Object { $_.Never -eq $Never -and $_.Name -ceq $Name -and (-not $_.Pkg -or $Pkg -eq $_.Pkg -or $Pkg.EndsWith('/' + $_.Pkg)) }).Count -gt 0
}
$JsonDir = [IO.Directory]::CreateDirectory($JsonDir).FullName
$firstArgs = @()
if ($Timeout) { $firstArgs += @('-timeout', $Timeout) }
if ($Group) {
    Write-Host "[$Group] starting go test"
    $result = Invoke-GoTestJson -GoArgs ($firstArgs + $Packages) -JsonFile (Join-Path $JsonDir "gotest-$Group.json")
    Write-Host "[$Group] go test exit code $($result.ExitCode)"
    if ($result.ExitCode -ne 0 -and !$result.Failed.Count -and !$result.PkgFail.Count) { $result.PkgFail.Add($Group) }
    return $result
}

$allowlist = Read-Allowlist $AllowlistPath
$rerunJson = Join-Path $JsonDir 'gotest-rerun.json'
if ($ParallelEmu) {
    $emu = 'modavd/internal/emu'
    $all = @(go list @Packages)
    if ($LASTEXITCODE -ne 0 -or $all -cnotcontains $emu -or $all.Count -lt 2) { throw 'Unexpected package list' }
    # Stable by name, even for newly added tests. The complementary -skip covers examples and fuzz seeds as well.
    $tests = @(go test -list '^Test' $emu | Where-Object { $_ -cmatch '^Test\w*$' } | Sort-Object -Unique -CaseSensitive)
    if ($LASTEXITCODE -ne 0) { throw 'Cannot list emu tests' }
    $half = @($tests | Where-Object { [Security.Cryptography.SHA256]::HashData($utf8.GetBytes($_))[0] % 2 -eq 0 })
    $pattern = '^(' + ($half -join '|') + ')$'
    $other = @($all | Where-Object { $_ -cne $emu })
    # Reserve room under CreateProcessW's 32,767 characters for Go, the test binary and their flags.
    if (!$half.Count -or $half.Count -eq $tests.Count -or $pattern.Length -gt 24000 -or ($other -join ' ').Length -gt 24000) {
        Write-Warning "Empty partition or long argument list (pattern: $($pattern.Length) chars). Running unsharded."
        $ParallelEmu = $false
    }
}
if ($ParallelEmu) {
    $groups = @(
        @{ Name = 'emu-1'; Args = @('-run', $pattern, $emu) }
        @{ Name = 'emu-2'; Args = @('-skip', $pattern, $emu) }
        @{ Name = 'other'; Args = $other }
    )
    $entry = $PSCommandPath
    $parts = @($groups | ForEach-Object -ThrottleLimit 3 -Parallel {
        & $using:entry -Group $_.Name -Packages $_.Args -JsonDir $using:JsonDir -Timeout $using:Timeout
    })
    if ($parts.Count -ne $groups.Count) { throw 'Missing Go test results' }
    $failedGroups = @($parts | Where-Object { $_.ExitCode -ne 0 })
    $first = @{
        ExitCode = [int]($failedGroups.Count -gt 0)
        Failed = @(foreach ($part in $parts) { $part.Failed })
        PkgFail = @(foreach ($part in $parts) { $part.PkgFail })
        Times = @(foreach ($part in $parts) { $part.Times })
        PkgTimes = @(foreach ($part in $parts) { $part.PkgTimes })
    }
} else {
    $first = Invoke-GoTestJson -GoArgs ($firstArgs + $Packages) -JsonFile (Join-Path $JsonDir 'gotest.json')
}
Write-Host "go test exit code $($first.ExitCode); $($first.Failed.Count) failed tests, $($first.PkgFail.Count) packages failed as a whole"

# ---- timing summary
$sb = [Text.StringBuilder]::new()
[void]$sb.AppendLine('### go test timing')
$slow = @($first.Times | Where-Object { $_.Pkg -like "*/$SlowPackage" -and $_.Test -and -not $_.Test.Contains('/') } | Sort-Object Elapsed -Descending | Select-Object -First $Top)
if ($slow) {
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine("Slowest $($slow.Count) top-level tests in ``$SlowPackage`` (wall time including parallel subtests):")
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('| Test | Seconds |')
    [void]$sb.AppendLine('|---|---|')
    foreach ($t in $slow) { [void]$sb.AppendLine(('| `{0}` | {1:N2} |' -f $t.Test, $t.Elapsed)) }
}
$slowPk = @($first.PkgTimes | Group-Object Pkg | ForEach-Object {
    $_.Group | Sort-Object Elapsed -Descending | Select-Object -First 1
} | Sort-Object Elapsed -Descending | Select-Object -First 10)
if ($slowPk) {
    [void]$sb.AppendLine('')
    [void]$sb.AppendLine('Slowest packages (longest invocation per package):')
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
$never = [Collections.Generic.List[string]]::new()     # marked "!": never rerun, always fails
foreach ($f in $first.Failed) {
    $topName = Get-TopLevel $f.Test
    if (Find-Entry $allowlist $f.Pkg $topName $true) {
        $label = "$($f.Pkg) $topName"
        if (-not $never.Contains($label)) { $never.Add($label) }
        continue
    }
    if (-not $byPkg.Contains($f.Pkg)) { $byPkg[$f.Pkg] = [Collections.Generic.List[string]]::new() }
    if (-not $byPkg[$f.Pkg].Contains($topName)) { $byPkg[$f.Pkg].Add($topName) }
}

$flaky = [Collections.Generic.List[string]]::new()            # on the allowlist, failed then passed: green
$unlistedPassed = [Collections.Generic.List[string]]::new()   # not on the allowlist, failed then passed: still red
$stillFailing = [Collections.Generic.List[string]]::new()     # failed twice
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
        $label = "$pkg $name"
        if ($broken -or $failedAgain -contains $name) { $stillFailing.Add($label) }
        elseif (Find-Entry $allowlist $pkg $name $false) { $flaky.Add($label) }
        else { $unlistedPassed.Add($label) }
    }
}

foreach ($label in $flaky) { Write-Host "::warning title=Flaky test::$label failed the first run and passed on rerun (on the retry allowlist)" }
foreach ($label in $unlistedPassed) { Write-Host "::error title=Unregistered flaky test::$label failed the first run and passed on rerun, but it is not on scripts/ci-retry-allowlist.txt, so the step still fails. If this is environment or test jitter, add it to the list." }
foreach ($label in $never) { Write-Host "::error title=Test failed::$label failed (not rerun: marked as a suspected product race)" }
foreach ($label in $stillFailing) { Write-Host "::error title=Test failed::$label failed twice" }

$out = [Text.StringBuilder]::new()
if ($flaky.Count -gt 0) {
    [void]$out.AppendLine('### Flaky tests on the allowlist (failed the first run, passed on rerun)')
    [void]$out.AppendLine('')
    foreach ($label in $flaky) { [void]$out.AppendLine("- ``$label``") }
    [void]$out.AppendLine('')
}
if ($unlistedPassed.Count -gt 0 -or $stillFailing.Count -gt 0 -or $never.Count -gt 0) {
    [void]$out.AppendLine('### Failed tests')
    [void]$out.AppendLine('')
    foreach ($label in $unlistedPassed) { [void]$out.AppendLine("- ``$label``: 未登记：第一次失败、重跑通过。确认是环境或测试抖动的，加进 ``scripts/ci-retry-allowlist.txt``；未登记的失败不会被重跑放行，步骤仍然失败。") }
    foreach ($label in $stillFailing) { [void]$out.AppendLine("- ``$label``: " + $(if (Find-Entry $allowlist ($label -split ' ')[0] ($label -split ' ')[1] $false) { 'failed twice (on the allowlist, but the rerun failed too)' } else { '未登记：第一次失败、重跑仍失败' })) }
    foreach ($label in $never) { [void]$out.AppendLine("- ``$label``: not rerun, suspected product race (see ModAVD/ModAVD#403)") }
}
Add-Summary $out.ToString()

if ($unlistedPassed.Count -gt 0 -or $stillFailing.Count -gt 0 -or $never.Count -gt 0) { exit 1 }
exit 0
