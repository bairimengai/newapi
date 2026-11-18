#requires -Version 7.0
param(
    [Parameter(Mandatory=$true)][string]$CredentialFile,
    [Parameter(Mandatory=$true)][string]$ResultFile,
    [string]$MailpitUrl = 'http://127.0.0.1:8026'
)
$ErrorActionPreference = 'Stop'
$newapiCredentials = Get-Content -LiteralPath $CredentialFile -Raw | ConvertFrom-Json
$newapiBase = $newapiCredentials.base_url.TrimEnd('/')
if ($newapiBase -ne 'http://127.0.0.1:3001' -or $MailpitUrl -ne 'http://127.0.0.1:8026') { throw 'This smoke script is restricted to the isolated local gateway and Mailpit.' }
$newapiReceipt = [ordered]@{started=(Get-Date).ToUniversalTime().ToString('o');base_url=$newapiBase;checks=@()}
$newapiAnonymous = Invoke-WebRequest -Uri "$newapiBase/api/line-manager/config" -SkipHttpErrorCheck
if ($newapiAnonymous.StatusCode -ne 401) { throw 'Anonymous line configuration access must return HTTP 401.' }
$newapiReceipt.checks += 'anonymous administrator API rejected (401)'
$newapiLoginBody = @{username=$newapiCredentials.username;password=$newapiCredentials.password} | ConvertTo-Json -Compress
$newapiLogin = Invoke-RestMethod -Uri "$newapiBase/api/user/login" -Method Post -ContentType 'application/json' -Body $newapiLoginBody -SessionVariable newapiSession
if (-not $newapiLogin.success -or -not $newapiLogin.data.access_token) { throw 'Native administrator login did not issue a dashboard session.' }
$newapiHeaders = @{Authorization='Bearer ' + $newapiLogin.data.access_token}
$newapiReceipt.checks += 'native administrator password login and bearer session'

function Invoke-NewapiSmoke {
    param([string]$Method,[string]$Path,$Body)
    $newapiArgs = @{Uri="$newapiBase$Path";Method=$Method;Headers=$newapiHeaders;WebSession=$newapiSession;TimeoutSec=20}
    if ($null -ne $Body) { $newapiArgs.ContentType='application/json';$newapiArgs.Body=$Body | ConvertTo-Json -Depth 60 -Compress }
    $newapiResponse = Invoke-RestMethod @newapiArgs
    if (-not $newapiResponse.success) { throw "Native API operation failed: $Method $Path" }
    return $newapiResponse
}

$newapiStatus = Invoke-NewapiSmoke GET '/api/line-manager/status'
if (-not $newapiStatus.data.worker_running) { throw 'Line background workers are not running.' }
$newapiOriginal = (Invoke-NewapiSmoke GET '/api/line-manager/config').data
$newapiOriginalJSON = $newapiOriginal.config | ConvertTo-Json -Depth 60 -Compress
$newapiCurrent = $newapiOriginal
$newapiSmtpOriginal = @{}
$newapiSmtpChanged = $false
$newapiTestChannelID = $null
try {
    $newapiPublished = (Invoke-NewapiSmoke PUT '/api/line-manager/config' @{expected_revision=$newapiCurrent.revision;config=$newapiCurrent.config;note='Local HTTP verification checkpoint'}).data
    $newapiConflictBody = @{expected_revision=$newapiOriginal.revision;config=$newapiOriginal.config} | ConvertTo-Json -Depth 60 -Compress
    $newapiConflict = Invoke-WebRequest -Uri "$newapiBase/api/line-manager/config" -Method Put -Headers $newapiHeaders -WebSession $newapiSession -ContentType 'application/json' -Body $newapiConflictBody -SkipHttpErrorCheck
    if ($newapiConflict.StatusCode -ne 409) { throw 'Stale configuration publish must return HTTP 409.' }
    $newapiChanged = $newapiOriginalJSON | ConvertFrom-Json
    $newapiChanged.quality.min_output_tokens = 1
    $newapiCurrent = (Invoke-NewapiSmoke PUT '/api/line-manager/config' @{expected_revision=$newapiPublished.revision;config=$newapiChanged;note='Local HTTP temporary quality change'}).data
    $newapiCurrent = (Invoke-NewapiSmoke POST '/api/line-manager/rollback' @{expected_revision=$newapiCurrent.revision;revision=$newapiPublished.revision;note='Local HTTP restore checkpoint'}).data
    if ($newapiCurrent.config.quality.min_output_tokens -ne $newapiOriginal.config.quality.min_output_tokens) { throw 'HTTP rollback failed to restore configuration.' }
    $newapiReceipt.checks += 'configuration publish, database CAS conflict, and historical rollback'

    $null = Invoke-NewapiSmoke GET '/api/user/self'
    $null = Invoke-NewapiSmoke GET '/api/channel/?p=0&page_size=10'
    $null = Invoke-NewapiSmoke GET '/api/log/?p=0&page_size=10'
    $null = Invoke-NewapiSmoke GET '/api/line-manager/traces?start_time=0&user_id=1&token_id=1&error_code=fixture_error'
    $newapiCSV = Invoke-WebRequest -Uri "$newapiBase/api/line-manager/traces/export" -Headers $newapiHeaders -WebSession $newapiSession
    if ($newapiCSV.Headers.'Content-Type' -notlike '*text/csv*' -or $newapiCSV.Content -notmatch 'request_id,created_at,user_id,token_id') { throw 'Trace CSV response is invalid.' }
    $newapiReceipt.checks += 'native account/channel/log queries and enhanced trace filtering/CSV'

    $newapiOptions = (Invoke-NewapiSmoke GET '/api/option/').data
    foreach ($newapiKey in @('SMTPServer','SMTPPort','SMTPFrom','SMTPAccount','SMTPSSLEnabled','SMTPStartTLSEnabled')) {
        $newapiOption = $newapiOptions | Where-Object key -EQ $newapiKey | Select-Object -First 1
        $newapiSmtpOriginal[$newapiKey] = [string]$newapiOption.value
    }
    if ($newapiSmtpOriginal.SMTPServer -and $newapiSmtpOriginal.SMTPServer -ne 'mailpit') { throw 'Preserving an existing non-test SMTP server; local mail test was not run.' }
    $newapiSmtpChanged = $true
    foreach ($newapiOption in @(@{key='SMTPServer';value='mailpit'},@{key='SMTPPort';value='1025'},@{key='SMTPFrom';value='alerts@example.invalid'},@{key='SMTPAccount';value=''},@{key='SMTPSSLEnabled';value='false'},@{key='SMTPStartTLSEnabled';value='false'})) {
        $null = Invoke-NewapiSmoke PUT '/api/option/' $newapiOption
    }
    $newapiTag = [guid]::NewGuid().ToString('N').Substring(0,8)
    $newapiRecipient = "local-smoke-$newapiTag@example.invalid"
    $newapiChannel = (Invoke-NewapiSmoke POST '/api/channel/' @{mode='single';channel=@{type=1;name="Local verification $newapiTag";key='fixture-only-not-a-real-provider-key';status=1;models='smoke-provider-model';group='default';base_url='http://127.0.0.1:9';weight=1;priority=0}}).data
    $newapiTestChannelID = [int]$newapiChannel.id
    if ($newapiTestChannelID -lt 1) { throw 'Native test channel was not created.' }
    $newapiMailConfig = $newapiOriginalJSON | ConvertFrom-Json
    $newapiMailConfig.notifications.enabled = $true
    $newapiMailConfig.notifications.recipients = @($newapiRecipient)
    $newapiMailConfig.routing.lines = @(@{id="smoke-$newapiTag";version=1;enabled=$true;budget=@{candidate=1;channel=1;line=1;total=1;timeout_ms=1000};pools=@(@{alias='smoke-public-model';mode='sequential';channels=@(@{id=$newapiTestChannelID;enabled=$true;priority=0;weight=1;model_mode='rotate';models=@(@{name='smoke-provider-model';enabled=$true})})})})
    $newapiCurrent = (Invoke-NewapiSmoke PUT '/api/line-manager/config' @{expected_revision=$newapiCurrent.revision;config=$newapiMailConfig;note='Local Mailpit delivery verification; no live upstream request'}).data
    $null = Invoke-NewapiSmoke POST '/api/line-manager/states/action' @{key="channel:$newapiTestChannelID";action='disable';duration_seconds=0;reason='Local SMTP verification; fixture channel only'}
    $newapiDelivered = @()
    $newapiDeadline = (Get-Date).AddSeconds(25)
    do {
        $newapiInbox = Invoke-RestMethod -Uri "$MailpitUrl/api/v1/messages" -TimeoutSec 10
        $newapiDelivered = @($newapiInbox.messages | Where-Object { @($_.To | Where-Object Address -EQ $newapiRecipient).Count -gt 0 })
        if ($newapiDelivered.Count -gt 0) { break }
        Start-Sleep -Milliseconds 500
    } while ((Get-Date) -lt $newapiDeadline)
    if ($newapiDelivered.Count -eq 0) { throw 'The durable outbox did not deliver to local Mailpit within 25 seconds.' }
    $newapiMail = Invoke-RestMethod -Uri "$MailpitUrl/api/v1/message/$($newapiDelivered[0].ID)" -TimeoutSec 10
    if ($newapiMail.HTML -notlike "*smoke-$newapiTag*" -or $newapiMail.HTML -notlike '*smoke-public-model*') { throw 'The alert did not explain its affected line and entry model.' }
    if ($newapiMail.HTML -like '*fixture-only-not-a-real-provider-key*') { throw 'Alert content must not expose channel credentials.' }
    $newapiIncidents = (Invoke-NewapiSmoke GET '/api/line-manager/incidents').data.items
    $newapiSent = @($newapiIncidents | Where-Object { $_.key -eq "channel:$newapiTestChannelID" -and $_.delivery -eq 'sent' })
    if ($newapiSent.Count -eq 0) { throw 'Mailpit received the message but the durable outbox was not marked sent.' }
    $newapiReceipt.checks += 'native SMTP settings -> durable health outbox -> actual local Mailpit delivery with affected line/model and no channel key'
    $newapiReceipt.mailpit_message_id = $newapiDelivered[0].ID
    $newapiReceipt.fixture_channel_id = $newapiTestChannelID
    $newapiReceipt.fixture_channel_status = 'manually disabled; no provider request was made'
} finally {
    $newapiCurrent = (Invoke-NewapiSmoke GET '/api/line-manager/config').data
    $newapiRestoredConfig = $newapiOriginalJSON | ConvertFrom-Json
    $null = Invoke-NewapiSmoke PUT '/api/line-manager/config' @{expected_revision=$newapiCurrent.revision;config=$newapiRestoredConfig;note='Restore configuration after isolated HTTP/SMTP verification'}
    if ($newapiSmtpChanged) {
        foreach ($newapiKey in $newapiSmtpOriginal.Keys) { $null = Invoke-NewapiSmoke PUT '/api/option/' @{key=$newapiKey;value=$newapiSmtpOriginal[$newapiKey]} }
    }
}
$newapiReceipt.completed = (Get-Date).ToUniversalTime().ToString('o')
$newapiReceipt | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath $ResultFile -Encoding UTF8
Write-Output "Local HTTP and Mailpit verification passed. Receipt: $ResultFile"
