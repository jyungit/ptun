# Embedded by ptun. The request is data supplied by the running B session.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

function Get-PtunNetwork {
    $routes = @(Get-NetRoute -DestinationPrefix '0.0.0.0/0' -PolicyStore ActiveStore |
        Sort-Object { $_.RouteMetric + $_.InterfaceMetric })
    if (!$routes.Count) { throw 'No default IPv4 route' }
    $best = $routes[0]
    foreach ($r in $routes) {
        if ($r.RouteMetric + $r.InterfaceMetric -ne $best.RouteMetric + $best.InterfaceMetric) { break }
        if ($r.ifIndex -ne $best.ifIndex) { throw 'Ambiguous default route' }
    }
    $profiles = @(Get-NetConnectionProfile -InterfaceIndex $best.ifIndex)
    if ($profiles.Count -ne 1) { throw 'Ambiguous network profile' }
    $alias = $profiles[0].InterfaceAlias
    if (!$alias -or $alias -eq 'Any' -or [Management.Automation.WildcardPattern]::ContainsWildcardCharacters($alias)) {
        throw 'Cannot restrict the rule to this interface'
    }
    return @{ Index = $best.ifIndex; Interface = $alias; Profile = [string]$profiles[0].NetworkCategory }
}

function Test-PtunPort($ports, $port) {
    foreach ($item in $ports) {
        if ($item -eq 'Any' -or $item -eq [string]$port) { return $true }
        if ($item -match '^(\d+)-(\d+)$' -and [int]$Matches[1] -le $port -and [int]$Matches[2] -ge $port) { return $true }
    }
    return $false
}

function Get-PtunRuleState($net) {
    if ($net.Profile -notin 'Private','Public') { return 'managed' }
    $policy = Get-NetFirewallProfile -Name $net.Profile -PolicyStore ActiveStore
    if ($policy.Enabled -eq 'False' -or $net.Interface -in $policy.DisabledInterfaceAliases) { return 'off' }
    if ($policy.AllowInboundRules -eq 'False' -or $policy.AllowLocalFirewallRules -eq 'False') { return 'managed' }

    $fallback = 'missing'
    $allowed = $false
    $restricted = $false
    $inbound = @{}
    foreach ($rule in Get-NetFirewallRule -PolicyStore ActiveStore -Enabled True -Direction Inbound) {
        if (!$rule.Owner -and !$rule.PolicyAppId) { $inbound[$rule.InstanceID] = $rule }
    }
    $filters = Get-NetFirewallApplicationFilter -PolicyStore ActiveStore
    foreach ($app in $filters) {
        if ($app.Package -or $app.Program -notin 'Any',$request.Program) { continue }
        $specific = $app.Program -ne 'Any'
        $rule = $inbound[$app.InstanceID]
        if (!$rule) { continue }
        $ports = $rule | Get-NetFirewallPortFilter
        if ($ports.Protocol -notin 'Any','UDP','17') { continue }
        if (!(Test-PtunPort $ports.LocalPort $request.Port)) {
            if ($specific -and $rule.Action -eq 'Allow' -and $fallback -eq 'missing') { $fallback = 'port' }
            continue
        }
        if ($rule.Profile -ne 'Any' -and $net.Profile -notin ([string]$rule.Profile -split ',\s*')) {
            if ($specific -and $rule.Action -eq 'Allow') {
                $fallback = 'profile'
                $net.OtherProfile = [string]$rule.Profile
            }
            continue
        }
        if (($rule | Get-NetFirewallServiceFilter).Service -ne 'Any') { continue }
        $aliases = ($rule | Get-NetFirewallInterfaceFilter).InterfaceAlias
        if ('Any' -notin $aliases -and $net.Interface -notin $aliases) {
            if ($specific -and $rule.Action -eq 'Allow') { $fallback = 'interface' }
            continue
        }
        # Do not try to override a possible block or widen a restricted allow.
        if ($rule.Action -eq 'Block') { return 'blocked' }
        $addresses = $rule | Get-NetFirewallAddressFilter
        $types = ($rule | Get-NetFirewallInterfaceTypeFilter).InterfaceType
        $security = $rule | Get-NetFirewallSecurityFilter
        if ('Any' -notin $addresses.LocalAddress -or 'Any' -notin $addresses.RemoteAddress -or
            $security.Authentication -ne 'NotRequired' -or $security.RemoteUser -ne 'Any' -or
            $security.RemoteMachine -ne 'Any' -or $security.LocalUser -ne 'Any' -or
            'Any' -notin $ports.RemotePort -or 'Any' -notin $types -or $rule.PrimaryStatus -ne 'OK') {
            $restricted = $true
        } elseif ($rule.Action -eq 'Allow') { $allowed = $true }
    }
    if ($allowed) { return 'allowed' }
    if ($restricted) { return 'restricted' }
    if ($policy.DefaultInboundAction -eq 'Allow') { return 'open' }
    return $fallback
}

function Test-PtunScope($net) {
    return ($net.Index -eq $request.Index -and $net.Interface -eq $request.Interface -and $net.Profile -eq $request.Profile)
}

$network = Get-PtunNetwork
$state = Get-PtunRuleState $network
if (!$request.Event) {
    $network.Code = $state
    ConvertTo-Json -InputObject $network -Compress
    exit 0
}

# Re-evaluate the current policy and the exact target after UAC consent.
if (!(Test-PtunScope $network)) { exit 21 }
if ($state -eq 'allowed') { exit 0 }
if ($state -notin 'missing','profile','port','interface') { exit 21 }
$port = [int]$request.Port
$program = (Get-Process -Id $request.PID).Path
if (!$program -or $program -ne $request.Program -or $port -lt 1 -or $port -gt 65535) { exit 21 }
if (!(Get-NetUDPEndpoint -LocalPort $port -OwningProcess $request.PID -ErrorAction SilentlyContinue)) { exit 21 }
if (!(Test-PtunScope (Get-PtunNetwork))) { exit 21 }
$live = [Threading.EventWaitHandle]::OpenExisting($request.Event)
$live.Dispose()
New-NetFirewallRule -DisplayName "ptun UDP $port ($($network.Profile) - $($network.Interface))" -Direction Inbound -Action Allow -Protocol UDP -LocalPort $port -Program $program -Profile $network.Profile -InterfaceAlias $network.Interface | Out-Null
exit 0
