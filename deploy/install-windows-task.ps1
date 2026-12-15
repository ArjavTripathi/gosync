param(
    [Parameter(Mandatory = $true)][string]$SyncFolder,
    [string]$Exe = "$env:LOCALAPPDATA\gosync\gosync.exe"
)
$action = New-ScheduledTaskAction -Execute $Exe -Argument "run" -WorkingDirectory $SyncFolder
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
Register-ScheduledTask -TaskName "GoSync" -Action $action -Trigger $trigger -Settings $settings -Description "GoSync folder agent" -Force
Start-ScheduledTask -TaskName "GoSync"
