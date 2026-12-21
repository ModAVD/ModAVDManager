# Windows native component entry used unchanged by PR previews and released tags.
# Never creates a tag, GitHub Release or emulator root. The input checkout stays clean.
param(
    [Parameter(Mandatory)][string]$Version,
    [Parameter(Mandatory)][string]$SourceSHA,
    [Parameter(Mandatory)][string]$OutputZip,
    [string]$WorkDir
)
$ErrorActionPreference = 'Stop'
Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    $argv = @('-B', '-I', '-X', 'utf8', "$PSScriptRoot/build_component.py", 'win-x64',
        '--version', $Version, '--revision', $SourceSHA, '--output', $OutputZip)
    if ($WorkDir) { $argv += @('--work-dir', $WorkDir) }
    & python @argv
    if ($LASTEXITCODE -ne 0) { throw "Windows component build failed ($LASTEXITCODE)" }
} finally { Pop-Location }
