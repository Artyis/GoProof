$ErrorActionPreference = 'Stop'
$version = '0.3.0'
$pkg = "goproof-$version-windows-amd64-portable"
$url = "https://github.com/Artyis/GoProof/releases/download/v$version"
$tmp = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
$dest = Join-Path $env:LOCALAPPDATA "GoProof\$pkg"
New-Item $tmp -ItemType Directory | Out-Null
try {
    $archive = Join-Path $tmp "$pkg.zip"
    Invoke-WebRequest -UseBasicParsing "$url/$pkg.zip" -OutFile $archive
    $sums = (Invoke-WebRequest -UseBasicParsing "$url/SHA256SUMS").Content
    if ($sums -is [byte[]]) { $sums = [Text.Encoding]::UTF8.GetString($sums) }
    $expected = (Get-FileHash $archive -Algorithm SHA256).Hash + "  $pkg.zip"
    if (($sums -split '\r?\n') -notcontains $expected) { throw 'Checksum mismatch' }
    Expand-Archive $archive -DestinationPath $tmp
    if (Test-Path $dest) { throw "Already installed in $dest" }
    New-Item (Split-Path $dest) -ItemType Directory -Force | Out-Null
    Move-Item (Join-Path $tmp $pkg) $dest
    $env:Path = "$dest;$env:Path"
    & "$dest\goproof.exe" doctor
    if ($LASTEXITCODE -ne 0) { throw 'Check Go and the Visual C++ runtime' }
    Write-Host "Installed in $dest. PATH updated for this shell."
} finally {
    Remove-Item -Recurse -Force $tmp
}
