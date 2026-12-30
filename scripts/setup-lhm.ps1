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
if (Get-Process LibreHardwareMonitor -ErrorAction SilentlyContinue) { throw 'LibreHardwareMonitor를 트레이에서 종료한 뒤 다시 실행하세요.' }

# 공식 배포 파일을 버전과 SHA-256으로 고정해 직접 받습니다(winget이 필요 없습니다).
$pawnUrl = 'https://github.com/namazso/PawnIO.Setup/releases/download/2.2.0/PawnIO_setup.exe'
$pawnHash = '1f519a22e47187f70a1379a48ca604981c4fcf694f4e65b734aaa74a9fba3032'
$lhmUrl = 'https://github.com/LibreHardwareMonitor/LibreHardwareMonitor/releases/download/v0.9.6/LibreHardwareMonitor.zip'
$lhmHash = '086d9f1b5a99e643edc2cfaaac16051685b551e4c5ac0b32a57c58c0e529c001'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$ProgressPreference = 'SilentlyContinue'

function Get-Verified([string]$Url, [string]$Hash, [string]$Path) {
    Write-Host "내려받는 중: $Url"
    Invoke-WebRequest -Uri $Url -OutFile $Path -UseBasicParsing
    if ((Get-FileHash $Path -Algorithm SHA256).Hash -ne $Hash) { throw "해시가 일치하지 않아 중단합니다: $Url" }
}

# 확인한 파일이 실행 전에 바뀌지 않도록 관리자만 쓸 수 있는 Program Files에 받습니다.
$target = Join-Path $env:ProgramFiles 'LibreHardwareMonitor'
$work = Join-Path $env:ProgramFiles ('WattScope-setup-' + [guid]::NewGuid())
New-Item -ItemType Directory $work | Out-Null
try {
    $installed = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\PawnIO', 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\PawnIO' -ErrorAction SilentlyContinue |
        Where-Object { $_.DisplayVersion -and [version]$_.DisplayVersion -ge [version]'2.0.0' }
    if (-not $installed) {
        $setup = Join-Path $work 'PawnIO_setup.exe'
        Get-Verified $pawnUrl $pawnHash $setup
        $code = (Start-Process $setup -ArgumentList '-install', '-silent' -Wait -PassThru).ExitCode
        if ($code -eq 3010) { Write-Host 'PawnIO 적용에 재부팅이 필요합니다.' -ForegroundColor Yellow }
        elseif ($code -ne 0) { throw "PawnIO 설치 실패 (코드 $code)" }
    }
    if (-not (Test-Path (Join-Path $target 'LibreHardwareMonitor.exe'))) {
        $zip = Join-Path $work 'LibreHardwareMonitor.zip'
        Get-Verified $lhmUrl $lhmHash $zip
        Expand-Archive $zip -DestinationPath $target -Force
    }
}
finally { Remove-Item $work -Recurse -Force -ErrorAction SilentlyContinue }
Set-LhmConfig (Join-Path $target 'LibreHardwareMonitor.config')

# 웹 서버가 네트워크에 노출되지 않도록 외부에서 오는 8085 접속을 막습니다(이 PC 내부 접속은 그대로).
$rule = 'WattScope - block LibreHardwareMonitor web server'
if (-not (Get-NetFirewallRule -DisplayName $rule -ErrorAction SilentlyContinue)) {
    New-NetFirewallRule -DisplayName $rule -Direction Inbound -Protocol TCP -LocalPort 8085 -Action Block | Out-Null
}
# WattScope가 확인 창 없이 시작할 수 있게 예약 작업을 등록합니다(자동 실행 트리거는 없음).
# 실행 파일은 관리자만 바꿀 수 있는 Program Files에 있습니다.
$exePath = Join-Path $target 'LibreHardwareMonitor.exe'
$user = [Security.Principal.WindowsIdentity]::GetCurrent().Name
Register-ScheduledTask -TaskName 'WattScope-LHM' -Force `
    -Action (New-ScheduledTaskAction -Execute $exePath -WorkingDirectory $target) `
    -Principal (New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Highest) `
    -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero)) | Out-Null

# 이미 관리자 권한이므로 추가 확인 창 없이 바로 실행합니다.
Start-Process (Join-Path $target 'LibreHardwareMonitor.exe') -WorkingDirectory $target
