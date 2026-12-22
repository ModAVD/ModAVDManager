# Windows standalone policy/lifecycle checks with a minimal Unity API test double.
# Requires the .NET Framework C# compiler. Does not require Unity or a running VM.
# These are not Android rendering tests.
param()
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$csc = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
if (-not (Test-Path -LiteralPath $csc)) {
    $csc = Join-Path $env:WINDIR 'Microsoft.NET\Framework\v4.0.30319\csc.exe'
}
if (-not (Test-Path -LiteralPath $csc)) { throw '.NET Framework C# compiler not found' }
$source = Join-Path $repo 'docs\examples\unity\ModAVDHighRefresh.cs'
$test = Join-Path $PSScriptRoot 'test-unity-refresh\UnityApiStubTest.cs'
# Keep all generated executables outside the checkout.
$out = Join-Path ([IO.Path]::GetTempPath()) ('modavd-unity-refresh-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $out | Out-Null
try {
    foreach ($mode in @('legacy', 'modern')) {
        $exe = Join-Path $out ($mode + '.exe')
        $args = @('/nologo', ('/out:' + $exe))
        if ($mode -eq 'modern') { $args += '/define:UNITY_2022_2_OR_NEWER' }
        & $csc @args $source $test
        if ($LASTEXITCODE) { throw "$mode compilation failed" }
        & $exe
        if ($LASTEXITCODE) { throw "$mode tests failed" }
    }
} finally {
    # Known files only, never recursively remove any path.
    foreach ($name in @('legacy.exe', 'modern.exe')) {
        $file = Join-Path $out $name
        if (Test-Path -LiteralPath $file) { Remove-Item -LiteralPath $file -Force }
    }
    if (-not (Get-ChildItem -LiteralPath $out -Force)) {
        Remove-Item -LiteralPath $out -ErrorAction SilentlyContinue
    }
}
