# Lunaris Code CLI (OpenCode Engine) zero-admin installer for Windows PowerShell
$ErrorActionPreference = 'Stop'
$BaseUrl = if ($env:LUNARIS_DOWNLOAD_BASE) { $env:LUNARIS_DOWNLOAD_BASE } else { 'https://www.lunariscloud.com/download/cli' }
$InstallDir = if ($env:LUNARIS_INSTALL_DIR) { $env:LUNARIS_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Lunaris\bin' }

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$Dest = Join-Path $InstallDir 'lunaris.exe'
$Url = "$BaseUrl/lunaris-windows-amd64.exe"

Write-Host "正在下载 Lunaris Code CLI (windows/amd64)..." -ForegroundColor Cyan
$Temp = Join-Path $InstallDir ([guid]::NewGuid().ToString())
try {
  Invoke-WebRequest -Uri $Url -OutFile "$Temp.cli" -UseBasicParsing
  Invoke-WebRequest "$BaseUrl/SHA256SUMS" -OutFile "$Temp.sums" -UseBasicParsing
  $Sums = Get-Content -LiteralPath "$Temp.sums"
  if ($BaseUrl -eq 'https://www.lunariscloud.com/download/cli') {
    Invoke-WebRequest 'https://registry.npmjs.org/opencode-windows-x64/-/opencode-windows-x64-1.19.6.tgz' -OutFile "$Temp.tgz" -UseBasicParsing
    New-Item -ItemType Directory -Path "$Temp.unpack" | Out-Null
    tar.exe -xzf "$Temp.tgz" -C "$Temp.unpack" --strip-components 2 package/bin/opencode.exe
    if ($LASTEXITCODE) { throw 'OpenCode extraction failed' }
    Move-Item -LiteralPath "$Temp.unpack/opencode.exe" -Destination "$Temp.engine"
  } else {
    Invoke-WebRequest -Uri "$BaseUrl/opencode-windows-amd64.exe" -OutFile "$Temp.engine" -UseBasicParsing
  }
  foreach ($entry in @{'lunaris-windows-amd64.exe'="$Temp.cli"; 'opencode-windows-amd64.exe'="$Temp.engine"}.GetEnumerator()) {
    $hash = (Get-FileHash -LiteralPath $entry.Value -Algorithm SHA256).Hash
    if ($Sums -notcontains "$hash  $($entry.Key)") { throw "Invalid SHA256 for $($entry.Key)" }
  }
  Move-Item -LiteralPath "$Temp.engine" -Destination (Join-Path $InstallDir 'lunaris-opencode.exe') -Force
  Move-Item -LiteralPath "$Temp.cli" -Destination $Dest -Force
} finally {
  Remove-Item -LiteralPath "$Temp.cli", "$Temp.engine", "$Temp.sums", "$Temp.tgz", "$Temp.unpack/opencode.exe", "$Temp.unpack" -ErrorAction SilentlyContinue
}

$UserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not ($UserPath -split ';' | Where-Object { $_ -eq $InstallDir })) {
  $NextPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
  [Environment]::SetEnvironmentVariable('Path', $NextPath, 'User')
  $env:Path = "$env:Path;$InstallDir"
}

Write-Host ""
Write-Host "✓ Lunaris Code CLI 已安装至 $Dest" -ForegroundColor Green
& $Dest --version
Write-Host ""
Write-Host "立即运行 lunaris 即可登录并进入全屏 TUI！"
