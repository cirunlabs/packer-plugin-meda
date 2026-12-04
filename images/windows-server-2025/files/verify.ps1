# Smoke test run over SSH against the image booted under meda. It checks
# what the image promises a provisioner (meda docs/spikes/windows-guest.md,
# "What the image gives a provisioner"). The VM is thrown away afterwards;
# nothing here changes the pushed image.
$ErrorActionPreference = 'Stop'
$failed = @()
function Check([string]$name, [scriptblock]$test) {
    try {
        $r = & $test
        if ($r -eq $false) { throw 'check returned false' }
        Write-Output "ok   $name $(if ($r -is [string]) { $r })"
    } catch {
        Write-Output "FAIL $name : $_"
        $script:failed += $name
    }
}

$id = [Security.Principal.WindowsIdentity]::GetCurrent()
Check 'user is cirun' { $id.Name -like '*\cirun' }
Check 'cirun is an administrator' { ([Security.Principal.WindowsPrincipal]$id).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator) }
Check 'os' { (Get-CimInstance Win32_OperatingSystem).Caption -like '*Server 2025*' }
Check 'sshd running' { (Get-Service sshd).Status -eq 'Running' }
Check 'Cloudbase-Init installed' { [bool](Get-Service cloudbase-init -ErrorAction Stop) }
Check 'static IP from meda' { [bool](Get-NetIPAddress -AddressFamily IPv4 | Where-Object PrefixOrigin -eq 'Manual') }
# Which ports are reachable from outside is checked from the build host
# (template.pkr.hcl), where the firewall applies.
Check 'git' { & 'C:\Program Files\Git\cmd\git.exe' --version }
Check 'pwsh' { & 'C:\Program Files\PowerShell\7\pwsh.exe' -NoProfile -Command '$PSVersionTable.PSVersion.ToString()' }
Check 'zstd' { (& 'C:\Program Files\zstd\zstd.exe' -V) -join ' ' }
Check 'curl first on PATH' { (Get-Command curl.exe).Source -like 'C:\Program Files\curl\*' }
Check 'tar.exe' { & "$env:SystemRoot\System32\tar.exe" --version | Select-Object -First 1 }
Check 'actions runner' { (Get-Content 'C:\actions-runner\.meda-runner-version' -Raw).Trim() }
Check 'Go in the runner tool cache' {
    $go = Get-ChildItem 'C:\hostedtoolcache\windows\go' -Directory | Select-Object -First 1
    if (-not (Test-Path (Join-Path $go.FullName 'x64.complete'))) { throw 'no x64.complete' }
    $go.Name
}
Check 'RUNNER_TOOL_CACHE set' { [Environment]::GetEnvironmentVariable('RUNNER_TOOL_CACHE', 'Machine') -eq 'C:\hostedtoolcache\windows' }
# Host keys come from this VM's first sshd start, not from the image: every
# key file must be newer than sysprep-unattend.xml, which the image build
# writes in its seal stage, after deleting the keys and right before sysprep.
Check 'sshd host keys made on this VM' {
    $sealed = (Get-Item C:\ProgramData\meda\sysprep-unattend.xml).LastWriteTimeUtc
    $keys = Get-ChildItem C:\ProgramData\ssh\ssh_host_*_key
    if (-not $keys) { throw 'no host keys' }
    $old = $keys | Where-Object { $_.CreationTimeUtc -le $sealed }
    if ($old) { throw "made before the image was sealed: $($old.Name -join ',')" }
    "$($keys.Count) keys, image sealed $($sealed.ToString('u'))"
}
Check 'AutoLogonCount absent' { $null -eq (Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon').AutoLogonCount }

if ($failed) {
    Write-Output "smoke test failed: $($failed -join ', ')"
    exit 1
}
Write-Output 'smoke test passed'
