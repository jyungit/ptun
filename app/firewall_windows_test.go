package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestFirewallSessionGuard(t *testing.T) {
	s := makeSession()
	a := application{current: s, revision: 2}
	s.state.Running = true
	if _, err := a.execute(uiRequest{Action: "firewallCheck", Revision: 2, Config: settings{Role: "B"}}); err == nil {
		t.Fatal("accepted client mode")
	}
	s.shareCtx, s.sharePort = t.Context(), 45173
	if _, err := a.execute(uiRequest{Action: "firewallCheck", Revision: 1}); err == nil {
		t.Fatal("accepted stale revision")
	}
	req := uiRequest{Action: "firewallAllow", Revision: 2, ID: "wrong"}
	if _, err := a.execute(req); err == nil {
		t.Fatal("accepted apply without a check")
	}
	s.state.Firewall = &firewallReport{Port: 45173, Code: "profile", Profile: "Private", Interface: "WLAN", Index: 17, ID: "current"}
	if _, err := a.execute(req); err == nil {
		t.Fatal("accepted stale check")
	}
	req.ID = "current"
	s.since = time.Now()
	if _, err := a.execute(req); err == nil {
		t.Fatal("accepted apply while connected")
	}
	s.since = time.Time{}
	for _, code := range []string{"blocked", "restricted", "allowed", "managed", "checking", "applying", "error"} {
		s.state.Firewall.Code = code
		if _, err := a.execute(req); err == nil {
			t.Fatalf("accepted apply after %s", code)
		}
	}
}

// Exercise the actual embedded script with an isolated set of simulated
// NetSecurity cmdlets. Replace the write command itself before execution.
func TestFirewallPolicy(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	requireOK(t, err)
	bin := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	program, err := os.Executable()
	requireOK(t, err)
	r := firewallReport{Program: program, Port: 45173, Interface: "无线网络", Index: 17, Profile: "Private"}
	event := "Local\\ptun-test-firewall-" + fmt.Sprint(os.Getpid())
	handle, err := windows.CreateEvent(nil, 0, 0, utf16(event))
	requireOK(t, err)
	defer windows.CloseHandle(handle)
	run := func(scenario, eventName string, expectExit int) []byte {
		t.Helper()
		script := strings.ReplaceAll(firewallCommand(r, eventName), "New-NetFirewallRule", "Assert-PtunRule")
		script = "$case = '" + scenario + "'\n" + mockFirewall + script
		encoded := base64.StdEncoding.EncodeToString(utf16Bytes(script))
		cmd := exec.CommandContext(t.Context(), bin, "-NoProfile", "-NonInteractive", "-EncodedCommand", encoded)
		configureChild(cmd)
		out, err := cmd.Output()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != expectExit {
			if exit, ok := err.(*exec.ExitError); ok {
				t.Log(string(exit.Stderr))
			}
			t.Fatalf("%s: %v %s", scenario, err, out)
		}
		return out
	}
	for scenario, expected := range map[string]string{"profile": "profile", "port": "port", "allowed": "allowed", "blocked": "blocked", "restricted": "restricted", "interface": "interface", "other": "missing", "managed": "managed"} {
		var result firewallReport
		requireOK(t, json.Unmarshal(run(scenario, "", 0), &result))
		if result.Code != expected || result.Interface != r.Interface {
			t.Fatalf("%s: %+v", scenario, result)
		}
	}
	if !strings.Contains(string(run("profile", event, 0)), "scope-ok") {
		t.Fatal("did not reach the simulated rule writer")
	}
	if strings.Contains(string(run("allowed", event, 0)), "scope-ok") {
		t.Fatal("duplicate rule")
	}
	run("changed", event, 21)
	run("blocked", event, 21)
	run("stopped", event, 21)
}

const mockFirewall = `
function Get-NetRoute { @{ifIndex=17; RouteMetric=0; InterfaceMetric=30} }
function Get-NetConnectionProfile {
    $alias = if ($case -eq 'changed') {'Ethernet'} else {'无线网络'}
    @{InterfaceAlias=$alias; NetworkCategory='Private'}
}
function Get-NetFirewallProfile { @{Enabled='True'; AllowInboundRules=[string]($case -ne 'managed'); DefaultInboundAction='Block'} }
function Get-NetFirewallApplicationFilter {
    @{InstanceID='test';Program=if ($case -eq 'other') {'D:\old\ptun.exe'} else {$request.Program}}
    @{InstanceID='deny';Program='Any'}
}
function Get-NetFirewallRule {
    @{InstanceID='test';Action='Allow';PrimaryStatus='OK';Profile=if ($case -eq 'allowed' -or $case -eq 'restricted' -or $case -eq 'interface' -or $case -eq 'blocked') {'Private, Public'} else {'Public'}}
    if ($case -eq 'blocked') { @{InstanceID='deny';Action='Block';Profile='Any'} }
}
function Get-NetFirewallPortFilter { @{Protocol='UDP';RemotePort='Any';LocalPort=if ($case -eq 'port') {'123'} else {'45170-45180'}} }
function Get-NetFirewallServiceFilter { @{Service='Any'} }
function Get-NetFirewallInterfaceFilter { @{InterfaceAlias=if ($case -eq 'interface') {'VPN'} else {'Any'}} }
function Get-NetFirewallInterfaceTypeFilter { @{InterfaceType='Any'} }
function Get-NetFirewallSecurityFilter { @{Authentication='NotRequired';RemoteUser='Any';RemoteMachine='Any';LocalUser='Any'} }
function Get-NetFirewallAddressFilter { @{LocalAddress='Any';RemoteAddress=if ($case -eq 'restricted') {'LocalSubnet'} else {'Any'}} }
function Get-NetUDPEndpoint { $case -ne 'stopped' }
function Assert-PtunRule($Program,$Direction,$Protocol,$Action,$LocalPort,$Profile,$InterfaceAlias,$DisplayName) {
    if ($Program -ne $request.Program -or $Direction -ne 'Inbound' -or $Protocol -ne 'UDP' -or $Action -ne 'Allow' -or
        $LocalPort -ne 45173 -or $Profile -ne 'Private' -or $InterfaceAlias -ne '无线网络' -or $args.Count) { throw 'Unexpected scope' }
    [Console]::WriteLine('scope-ok')
}
`

func TestFirewallReadOnly(t *testing.T) {
	if os.Getenv("PTUN_FIREWALL_TEST") != "1" {
		t.Skip("opt-in read-only Windows policy query")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	r := runFirewall(ctx, firewallReport{Code: "checking", Port: 45173})
	if r.Code == "error" || r.Interface == "" || r.Program == "" {
		t.Fatal("unable to read local firewall policy", r.Code)
	}
	t.Log(r.Code, r.Profile)
}
