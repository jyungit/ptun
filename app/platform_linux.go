package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const exeSuffix = ""

func (*session) firewall(string, string) error {
	return errors.New("仅 Windows 共享端支持检查防火墙。")
}

func exclusiveLAN(*net.ListenConfig) {} // Linux rejects overlapping TCP listeners by default.

type childJob struct{}

func releaseJob(childJob) {}
func configureChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
func (p frpcProcess) start(ctx context.Context, bin, file string) (*exec.Cmd, childJob, error) {
	cmd := p.command(ctx, bin, file)
	configureChild(cmd)
	if err := cmd.Start(); err != nil {
		return nil, childJob{}, err
	}
	return cmd, childJob{}, nil
}

func configDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "ptun")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("请确认 %s 属于当前用户且权限为 0700", dir)
	}
	return dir, nil
}

// The user-owned key also works without a desktop keyring on Ubuntu Server.
func protect(src []byte, encrypt bool) ([]byte, error) {
	dir, err := configDir()
	if err != nil {
		return nil, err
	}
	name := filepath.Join(dir, "profile.key")
	if encrypt {
		f, e := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e == nil {
			var key [32]byte
			rand.Read(key[:])
			_, e = f.Write(key[:])
			if e = errors.Join(e, f.Close()); e != nil {
				return nil, e
			}
		} else if !os.IsExist(e) {
			return nil, e
		}
	}
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != 32 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("invalid ptun key file or permissions")
	}
	key, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	if encrypt {
		return aead.Seal(nil, nil, src, nil), nil
	}
	return aead.Open(nil, nil, src, nil)
}

func gateway() string {
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	best := ""
	var metric uint64
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, e := strconv.ParseUint(f[3], 16, 32)
		cost, e2 := strconv.ParseUint(f[6], 10, 32)
		gw, e3 := strconv.ParseUint(f[2], 16, 32)
		if e != nil || e2 != nil || e3 != nil || flags&3 != 3 || best != "" && cost >= metric {
			continue
		}
		var ip [4]byte
		binary.NativeEndian.PutUint32(ip[:], uint32(gw))
		if addr := netip.AddrFrom4(ip); addr.IsPrivate() {
			best, metric = addr.String(), cost
		}
	}
	return best
}

func desktop() {
	if err := runLinux(); err != nil {
		log.Fatal(err)
	}
}
func runLinux() error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("无法锁定配置目录，请确认 ptun 未在运行。%w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a := &application{dir: dir}
	defer a.close()
	ui, err := startUI(a)
	if err != nil {
		return err
	}
	defer ui.close()
	fmt.Println("ptun v" + version + " · 请在浏览器打开以下本机管理地址，链接含临时凭据，请勿转发。")
	fmt.Println(ui.url)
	fmt.Println("按 Ctrl+C 停止 ptun。")
	<-ctx.Done()
	return nil
}
