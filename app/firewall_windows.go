package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	utf16codec "unicode/utf16"

	"golang.org/x/sys/windows"
)

//go:embed firewall.ps1
var firewallScript string

func (r firewallReport) repairable() bool {
	switch r.Code {
	case "missing", "profile", "port", "interface":
		return r.ID != "" && r.Index > 0 && r.Interface != "" && (r.Profile == "Private" || r.Profile == "Public")
	}
	return false
}

// The browser can only refer to a previous check. Neither the command nor
// any part of the rule scope comes from the request body.
func (s *session) firewall(action, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shareCtx == nil || s.shareCtx.Err() != nil || !s.state.Running || s.state.Stopping {
		return errors.New("请先在 B 端开始共享。")
	}
	last := s.state.Firewall
	if last != nil && (last.Code == "checking" || last.Code == "applying") {
		return errors.New("防火墙操作正在进行。")
	}
	report := firewallReport{Code: "checking", Port: s.sharePort}
	if action == "firewallAllow" {
		if last == nil || !last.repairable() || id != last.ID || last.Port != s.sharePort || !s.since.IsZero() {
			return errors.New("连接或检查结果已变化，请重新检查。")
		}
		report = *last
		report.Code, report.ID = "applying", ""
	}
	s.state.Firewall = &report
	// Waiting for UAC must not block status requests, shutdown or the tunnel.
	go func() {
		result := runFirewall(s.shareCtx, report)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.shareCtx.Err() == nil {
			s.state.Firewall = &result
			if report.Code == "applying" {
				switch result.Code {
				case "verified":
					s.event(fmt.Sprintf("已复查 Windows 防火墙，找到匹配 UDP %d 的入站规则", report.Port))
				case "cancelled":
					s.event("已取消防火墙授权")
				default:
					s.event("未能确认 UDP 放行结果，请重新检查防火墙")
				}
			}
		}
	}()
	return nil
}

func runFirewall(parent context.Context, report firewallReport) firewallReport {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	apply := report.Code == "applying"
	report.Code = "error"
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return report
	}
	bin := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	program, err := os.Executable()
	if err != nil || apply && report.Program != program {
		return report
	}
	report.Program = program
	run := func(script string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, bin, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
		configureChild(cmd)
		cmd.Dir = system
		return cmd.Output()
	}
	if apply {
		// The elevated child must see a live request even after a delayed
		// consent prompt. Stopping sharing closes the event.
		event := "Local\\ptun-firewall-" + rand.Text()
		handle, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(event))
		if err != nil {
			return report
		}
		context.AfterFunc(ctx, func() { windows.CloseHandle(handle) })
		script := firewallCommand(report, event)
		encoded := base64.StdEncoding.EncodeToString(utf16Bytes(script))
		_, err = run(fmt.Sprintf(elevateFirewall, encoded))
		if err != nil {
			var exit *exec.ExitError
			report.Code = "failed"
			if errors.As(err, &exit) {
				switch exit.ExitCode() {
				case 20:
					report.Code = "cancelled"
				case 21:
					report.Code = "changed"
				}
			}
			return report
		}
	}
	out, err := run(firewallCommand(report, ""))
	var result firewallReport
	if err != nil || json.Unmarshal(out, &result) != nil || result.Code == "" {
		if apply {
			report.Code = "unverified"
		}
		return report
	}
	result.Port, result.Program = report.Port, program
	if apply {
		if result.Code == "allowed" && result.Index == report.Index && result.Profile == report.Profile && result.Interface == report.Interface {
			result.Code = "verified"
		} else {
			result.Code = "unverified"
		}
	} else {
		result.ID = rand.Text()
		if !result.repairable() {
			result.ID = ""
		}
	}
	return result
}

func utf16Bytes(s string) []byte {
	units := utf16codec.Encode([]rune(s))
	buf := make([]byte, len(units)*2)
	_, _ = binary.Encode(buf, binary.LittleEndian, units)
	return buf
}

func firewallCommand(r firewallReport, event string) string {
	data, _ := json.Marshal(struct {
		firewallReport
		PID   int
		Event string
	}{r, os.Getpid(), event})
	return "$env:PSModulePath = $PSHOME + '\\Modules'\n$request = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" +
		base64.StdEncoding.EncodeToString(data) + "')) | ConvertFrom-Json\n" + firewallScript
}

// Only the embedded, fixed-purpose script runs elevated. No writable
// temporary script, management credentials or profile are passed to UAC.
const elevateFirewall = `
$ErrorActionPreference = 'Stop'
$env:PSModulePath = $PSHOME + '\Modules'
try {
    $child = Start-Process -FilePath "$PSHOME\powershell.exe" -Verb RunAs -WindowStyle Hidden -Wait -PassThru -ArgumentList '-NoLogo -NoProfile -NonInteractive -EncodedCommand %s'
    exit $child.ExitCode
} catch {
    for ($e = $_.Exception; $e; $e = $e.InnerException) {
        if ($e.NativeErrorCode -eq 1223) { exit 20 }
    }
    exit 22
}
`
