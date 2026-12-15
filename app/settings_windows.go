package main

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const profileName = "profile.dat"

type mapping struct {
	Name     string
	Local    int
	Target   int
	Enabled  bool
	AllowLAN bool
}

type settings struct {
	Role     string
	Host     string
	Port     int
	Token    string
	Pair     string
	Mappings []mapping
	Services []mapping
	Lanes    int
	UDP      int
	Router   string
}

func defaults() settings {
	return settings{Role: "A", Port: 7001, Lanes: 4, UDP: 45173, Mappings: []mapping{}, Services: []mapping{}}
}
func loopback(port int) string { return fmt.Sprintf("127.0.0.1:%d", port) }
func loadSettings(dir string) (settings, error) {
	c := defaults()
	disk, err := os.ReadFile(filepath.Join(dir, profileName))
	if os.IsNotExist(err) {
		return c, nil
	}
	if err == nil {
		var raw []byte
		raw, err = protect(disk, false)
		if err == nil {
			err = json.Unmarshal(raw, &c)
		}
	}
	if err != nil {
		return defaults(), errors.New("配置读取失败。请使用保存配置时的 Windows 账户，或备份并移走 profile.dat。")
	}
	return c, nil
}
func saveSettings(dir string, c settings) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	sealed, err := protect(raw, true)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "settings-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(sealed)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, profileName))
}

func (c settings) rules() []mapping {
	if c.Role == "B" {
		return c.Services
	}
	return c.Mappings
}

func (c settings) active() []mapping {
	var active []mapping
	for _, m := range c.rules() {
		if m.Enabled {
			active = append(active, m)
		}
	}
	return active
}

func checkRules(rows []mapping, server bool) error {
	seen := make(map[int]bool)
	for i := range rows {
		m := &rows[i]
		m.Name = strings.TrimSpace(m.Name)
		if len([]rune(m.Name)) > 40 || strings.ContainsAny(m.Name, "\r\n\x00") {
			return fmt.Errorf("第 %d 行名称应在 40 个字符以内", i+1)
		}
		if m.Target < 1 || m.Target > 65535 || !server && (m.Local < 1 || m.Local > 65535) {
			return fmt.Errorf("第 %d 行端口必须是 1 到 65535 之间的整数", i+1)
		}
		if !m.Enabled {
			continue
		}
		port := m.Local
		if server {
			port = m.Target
		}
		if seen[port] {
			return fmt.Errorf("本机端口 %d 不能重复启用", port)
		}
		seen[port] = true
	}
	return nil
}

var dnsLabel = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func (c *settings) check(start bool) error {
	c.Host = strings.TrimSpace(c.Host)
	c.Router = strings.TrimSpace(c.Router)
	c.Pair = strings.TrimSpace(c.Pair)
	if c.Role != "A" && c.Role != "B" {
		return errors.New("请选择本机角色")
	}
	if c.Host != "" || start {
		if c.Host == "" {
			return errors.New("请填写 FRP 服务器地址")
		}
		if ip, e := netip.ParseAddr(c.Host); e != nil || ip.Zone() != "" {
			for _, s := range strings.Split(strings.TrimSuffix(c.Host, "."), ".") {
				if len(c.Host) > 253 || !dnsLabel.MatchString(s) {
					return errors.New("请只填写服务器 IP 或域名，端口填在右侧")
				}
			}
		}
	}
	for _, p := range []int{c.Port, c.UDP} {
		if p < 1 || p > 65535 {
			return errors.New("端口必须是 1 到 65535 之间的整数")
		}
	}
	if c.Lanes < 1 || c.Lanes > maxLanes {
		return fmt.Errorf("QUIC 并行连接数应在 1 到 %d 之间", maxLanes)
	}
	if err := checkRules(c.Mappings, false); err != nil {
		return err
	}
	if err := checkRules(c.Services, true); err != nil {
		return err
	}
	if start && c.Role == "B" && len(c.active()) == 0 {
		return errors.New("请至少启用一个端口")
	}
	if len(c.Token) > 4096 || strings.ContainsAny(c.Token, "\x00\r\n") {
		return errors.New("FRP Token 需要是单行字符串，最长 4096 字节")
	}
	if start && c.Token == "" {
		return errors.New("请填写 FRP Token")
	}
	if c.Router != "" {
		ip, err := netip.ParseAddr(c.Router)
		if err != nil || !ip.Is4() || !ip.IsPrivate() {
			return errors.New("网关请填写路由器的局域网 IPv4 地址，或留空自动识别")
		}
	}
	if c.Pair != "" || start {
		key, err := parsePair(c.Pair)
		if err != nil {
			return err
		}
		c.Pair = formatPair(key)
	}
	return nil
}

// 144 random bits and a short transcription checksum. Only this key is shared
// privately between A and B. The FRP login token is completely independent.
type pairKey [18]byte

func newPair() string {
	var key pairKey
	rand.Read(key[:])
	return formatPair(key)
}
func formatPair(key pairKey) string {
	sum := sha256.Sum256(key[:])
	plain := base32.StdEncoding.EncodeToString(append(key[:], sum[:2]...))
	var groups []string
	for i := 0; i < len(plain); i += 4 {
		groups = append(groups, plain[i:i+4])
	}
	return strings.Join(groups, "-")
}
func parsePair(s string) (pairKey, error) {
	var key pairKey
	s = strings.NewReplacer("-", "", " ", "", "\r", "", "\n", "", "\t", "").Replace(strings.ToUpper(s))
	if s == "" {
		return key, errors.New("请先在 B 端生成配对码，再粘贴到 A 端")
	}
	if len(s) == 32 {
		raw, err := base32.StdEncoding.DecodeString(s)
		if err == nil && len(raw) == 20 {
			copy(key[:], raw)
			if strings.ReplaceAll(formatPair(key), "-", "") == s {
				return key, nil
			}
		}
	}
	return pairKey{}, errors.New("配对码不完整或校验失败，请从 B 端重新复制")
}
func (key pairKey) derive(purpose string) []byte {
	// Fixed length and short constant context labels are within HKDF bounds.
	k, err := hkdf.Key(sha256.New, key[:], nil, "ptun/v1/"+purpose, ed25519.SeedSize)
	if err != nil {
		panic(err)
	}
	return k
}
func (key pairKey) name() string { return "ptun-" + hex.EncodeToString(key.derive("stcp-name")[:12]) }

// Deterministic role certificates allow offline trust bootstrap from one code.
// Each peer trusts only the opposite role's exact self-signed leaf.
func (key pairKey) certificate(server bool) (tls.Certificate, error) {
	label, usage, serial := "client", x509.ExtKeyUsageClientAuth, int64(1)
	if server {
		label, usage, serial = "server", x509.ExtKeyUsageServerAuth, 2
	}
	priv := ed25519.NewKeyFromSeed(key.derive("cert-" + label))
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), DNSNames: []string{"ptun.local"},
		NotBefore: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2120, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}, err
}
func (key pairKey) tlsConfig(server bool) (*tls.Config, error) {
	own, err := key.certificate(server)
	if err != nil {
		return nil, err
	}
	peer, err := key.certificate(!server)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(peer.Leaf)
	c := &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"ptun/3", "ptun/2"}, Certificates: []tls.Certificate{own}}
	if server {
		c.ClientCAs = pool
		c.ClientAuth = tls.RequireAndVerifyClientCert
	} else {
		c.ServerName = "ptun.local"
		c.RootCAs = pool
	}
	return c, nil
}

func gateway() string {
	size := uint32(16384)
	for range 3 {
		buf := make([]byte, size)
		head := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, head, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return ""
		}
		best := ""
		metric := uint32(0)
		for a := head; a != nil; a = a.Next {
			if a.OperStatus != windows.IfOperStatusUp || best != "" && metric <= a.Ipv4Metric {
				continue
			}
			for g := a.FirstGatewayAddress; g != nil; g = g.Next {
				ip := g.Address.IP()
				if ip.To4() != nil && ip.IsPrivate() {
					best, metric = ip.String(), a.Ipv4Metric
					break
				}
			}
		}
		return best
	}
	return ""
}
