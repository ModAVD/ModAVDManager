# Read-only version validation and local release-note/asset metadata generation.
param(
    [Parameter(Mandatory)][string]$Version,
    [Parameter(Mandatory)][ValidateSet('Validate', 'Notes')][string]$Mode,
    [string]$Notes,
    [string]$Assets,
    [string]$SourceSHA,
    [string]$SourceRef
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Compare-ReleaseVersion([string]$A, [string]$B) {
    $left, $right = $A.Split('.'), $B.Split('.')
    for ($i = 0; $i -lt 3; $i++) {
        $cmp = [Numerics.BigInteger]::Parse($left[$i]).CompareTo([Numerics.BigInteger]::Parse($right[$i]))
        if ($cmp) { return $cmp }
    }
    return 0
}

if ($Version -cnotmatch '^[0-9]+\.[0-9]+\.[0-9]+\z') { throw 'version must have three numeric parts, without v' }
if ($SourceRef -cne 'refs/heads/main') { throw 'dispatch this workflow on main' }
$head = git rev-parse --verify HEAD
if ($LASTEXITCODE -ne 0 -or $head -cne $SourceSHA) { throw 'checkout does not match the dispatched commit' }
$declared = [regex]::Matches([IO.File]::ReadAllText((Join-Path $PWD 'internal/buildinfo/buildinfo.go')), '(?m)^var Version = "([^"]+)"\r?$')
if ($declared.Count -ne 1 -or $declared[0].Groups[1].Value -cne $Version) { throw 'buildinfo.Version must match version' }

$tags = @(git tag --list)
if ($LASTEXITCODE -ne 0) { throw 'could not inspect Git tags' }
$previous = ''
foreach ($tag in $tags) {
    if ($tag -ceq "v$Version") { throw "tag already exists: $tag" }
    if ($tag -cmatch '^v([0-9]+\.[0-9]+\.[0-9]+)\z' -and (!$previous -or (Compare-ReleaseVersion $tag.Substring(1) $previous.Substring(1)) -gt 0)) {
        $previous = $tag
    }
}
if ($previous -and (Compare-ReleaseVersion $Version $previous.Substring(1)) -le 0) {
    throw "version must be greater than $previous"
}
if ($Mode -eq 'Validate') { return }
if (!$Notes -or !$Assets) { throw 'notes and assets paths are required' }
$Notes = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Notes)
$Assets = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Assets)

if ($previous) {
    $paths = @(git -c core.quotepath=false diff --name-only --diff-filter=A --no-renames "${previous}..HEAD" -- changelog.d/)
} else {
    $paths = @(git -c core.quotepath=false ls-tree -r --name-only HEAD -- changelog.d/)
}
if ($LASTEXITCODE -ne 0) { throw 'could not list new changelog fragments' }
[string[]]$paths = $paths
[Array]::Sort($paths, [StringComparer]::Ordinal)
$parts = [ordered]@{
    feat   = @{ Zh = '新增'; En = 'Added'; Lines = [System.Collections.Generic.List[string[]]]::new() }
    fix    = @{ Zh = '修复'; En = 'Fixed'; Lines = [System.Collections.Generic.List[string[]]]::new() }
    change = @{ Zh = '变更'; En = 'Changed'; Lines = [System.Collections.Generic.List[string[]]]::new() }
    remove = @{ Zh = '移除'; En = 'Removed'; Lines = [System.Collections.Generic.List[string[]]]::new() }
}
foreach ($p in $paths) {
    if ($p -cnotmatch '^changelog\.d/[^/]+\.(feat|fix|change|remove)\.md\z') { continue }
    $kind = $Matches[1]
    $lines = [IO.File]::ReadAllLines((Join-Path $PWD $p))
    if ($lines.Count -ne 2 -or [string]::IsNullOrWhiteSpace($lines[0]) -or [string]::IsNullOrWhiteSpace($lines[1])) {
        throw "expected two non-empty lines in $p"
    }
    $parts[$kind].Lines.Add($lines)
}
$body = [System.Collections.Generic.List[string]]::new()
foreach ($language in @('Zh', 'En')) {
    $lineNumber = if ($language -eq 'Zh') { 0 } else { 1 }
    foreach ($section in $parts.Values) {
        if (!$section.Lines.Count) { continue }
        $body.Add("## $($section[$language])")
        $body.Add('')
        foreach ($pair in $section.Lines) { $body.Add("- $($pair[$lineNumber])") }
        $body.Add('')
    }
}
if (!$body.Count) { $body.Add('无用户可见改动 / No user-visible changes') }
[IO.File]::WriteAllText($Notes, (($body -join "`n").TrimEnd() + "`n"))

$zip = "ModAVDManager-$Version-win-x64.zip"
$names = @(Get-ChildItem -LiteralPath $Assets -Force | ForEach-Object Name)
if ($names.Count -ne 1 -or $names[0] -cne $zip -or !(Test-Path -LiteralPath (Join-Path $Assets $zip) -PathType Leaf)) {
    throw 'unexpected manager release artifact contents'
}
# The manager ships one ASCII file name, so it is already byte-sorted.
$sha = (Get-FileHash -LiteralPath (Join-Path $Assets $zip) -Algorithm SHA256).Hash.ToLowerInvariant()
[IO.File]::WriteAllText((Join-Path $Assets 'SHA256SUMS.txt'), "$sha  $zip`n")
