# LibreHardwareMonitor 설치와 웹 서버 설정을 한 번에 합니다. 관리자 권한이 필요합니다.
param([string]$ConfigPath)  # 지정하면 설정 파일만 씁니다(테스트용).
$ErrorActionPreference = 'Stop'
# 오류가 나면 내용을 읽을 수 있게 창을 열어 둡니다.
trap {
    Write-Host $_ -ForegroundColor Red
    if ($ConfigPath) { exit 1 }
    Read-Host 'Enter를 누르면 닫습니다' | Out-Null
    exit 1
}

function Set-LhmConfig([string]$Path) {
    $doc = New-Object System.Xml.XmlDocument
    if (Test-Path $Path) { $doc.Load($Path) }
    else { $doc.LoadXml('<?xml version="1.0" encoding="utf-8"?><configuration><appSettings /></configuration>') }
    $settings = $doc.SelectSingleNode('/configuration/appSettings')
    $values = @{ runWebServerMenuItem = 'true'; listenerPort = '8085'; startMinMenuItem = 'true'; minTrayMenuItem = 'true'; minCloseMenuItem = 'true' }
    foreach ($key in $values.Keys) {
        $node = $settings.SelectSingleNode("add[@key='$key']")
        if (-not $node) {
            $node = $settings.AppendChild($doc.CreateElement('add'))
            $node.SetAttribute('key', $key)
        }
        $node.SetAttribute('value', $values[$key])
    }
    $doc.Save($Path)
}

if ($ConfigPath) { Set-LhmConfig $ConfigPath; exit 0 }

$admin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $admin) { throw '관리자 권한으로 실행하세요.' }
if (-not (Get-Command winget -ErrorAction SilentlyContinue)) { throw 'winget이 없습니다. Microsoft Store의 "앱 설치 관리자"를 설치하세요.' }
if (Get-Process LibreHardwareMonitor -ErrorAction SilentlyContinue) { throw 'LibreHardwareMonitor를 트레이에서 종료한 뒤 다시 실행하세요.' }

foreach ($id in 'namazso.PawnIO', 'LibreHardwareMonitor.LibreHardwareMonitor') {
    winget list --id $id --exact --accept-source-agreements | Out-Null
    if ($LASTEXITCODE -ne 0) {
        winget install --id $id --exact --accept-source-agreements --accept-package-agreements
        if ($LASTEXITCODE -ne 0) { throw "$id 설치 실패 (코드 $LASTEXITCODE)" }
    }
}

# 관리자 권한으로 실행할 파일은 일반 사용자가 바꿀 수 없는 Program Files에 둡니다.
$target = Join-Path $env:ProgramFiles 'LibreHardwareMonitor'
$roots = @("$env:LOCALAPPDATA\Microsoft\WinGet\Packages", "$env:ProgramFiles\WinGet\Packages") | Where-Object { Test-Path $_ }
$exe = $roots | ForEach-Object { Get-ChildItem $_ -Directory -Filter 'LibreHardwareMonitor.LibreHardwareMonitor*' } |
    ForEach-Object { Get-ChildItem $_.FullName -Recurse -Filter LibreHardwareMonitor.exe } | Select-Object -First 1
if ($exe) {
    New-Item -ItemType Directory -Force $target | Out-Null
    Copy-Item (Join-Path $exe.DirectoryName '*') $target -Recurse -Force
}
if (-not (Test-Path (Join-Path $target 'LibreHardwareMonitor.exe'))) { throw 'LibreHardwareMonitor.exe를 찾지 못했습니다.' }
Set-LhmConfig (Join-Path $target 'LibreHardwareMonitor.config')

# 웹 서버가 네트워크에 노출되지 않도록 외부에서 오는 8085 접속을 막습니다(이 PC 내부 접속은 그대로).
$rule = 'WattScope - block LibreHardwareMonitor web server'
if (-not (Get-NetFirewallRule -DisplayName $rule -ErrorAction SilentlyContinue)) {
    New-NetFirewallRule -DisplayName $rule -Direction Inbound -Protocol TCP -LocalPort 8085 -Action Block | Out-Null
}
# 이미 관리자 권한이므로 추가 확인 창 없이 바로 실행합니다.
Start-Process (Join-Path $target 'LibreHardwareMonitor.exe') -WorkingDirectory $target
