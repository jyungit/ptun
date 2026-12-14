package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxCatalogBytes = 1 << 20

// Only fields needed for the picker cross the authenticated signaling channel.
type sharedService struct {
	Name   string
	Target int
}

func publishedServices(rules []mapping) []sharedService {
	services := make([]sharedService, 0, len(rules))
	for _, rule := range rules {
		if rule.Enabled {
			services = append(services, sharedService{Name: rule.Name, Target: rule.Target})
		}
	}
	return services
}

func decodeServices(r io.Reader) ([]sharedService, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxCatalogBytes+1))
	if err != nil {
		return nil, err
	}
	var list []sharedService
	if len(raw) > maxCatalogBytes || json.Unmarshal(raw, &list) != nil || list == nil {
		return nil, errors.New("无法读取 B 端的服务列表")
	}
	seen := make(map[int]bool)
	for _, svc := range list {
		if svc.Target < 1 || svc.Target > 65535 || seen[svc.Target] || utf8.RuneCountInString(svc.Name) > 40 || strings.IndexFunc(svc.Name, unicode.IsControl) >= 0 {
			return nil, errors.New("B 端返回了无效的服务信息")
		}
		seen[svc.Target] = true
	}
	return list, nil
}

// The discovery request is separate from periodic address refresh. Do not
// query the peer on startup, retry in the background or persist the list.
func fetchServices(ctx context.Context, addr string, tc *tls.Config) ([]sharedService, error) {
	res, err := signalRequest(ctx, addr, tc, "/services")
	if err != nil {
		return nil, errors.New("无法连接 B 端，请确认配对码和共享状态后重试")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, errors.New("B 端暂不支持服务同步，请升级 B 端")
	}
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("B 端暂时无法提供服务列表，请稍后重试")
	}
	return decodeServices(res.Body)
}

// Each dialog owns one HTTP request. Closing it cancels only that visitor.
func (a *application) services(ctx context.Context, c settings) ([]sharedService, error) {
	if c.Role != "A" {
		return nil, errors.New("仅访问端可获取共享服务")
	}
	if err := c.check(true); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	a.mu.Lock()
	active := a.current
	a.mu.Unlock()
	var list []sharedService
	var err error
	if active.snapshot().Running {
		list, err = active.lookupServices(ctx)
	} else {
		temp := makeSession()
		err = temp.withSignal(ctx, a.dir, c, func(ctx context.Context) error {
			var lookupErr error
			list, lookupErr = temp.lookupServices(ctx)
			return lookupErr
		})
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, errors.New("获取服务超时，请检查 B 端和 FRP 设置")
	}
	return list, err
}

func (s *session) lookupServices(ctx context.Context) ([]sharedService, error) {
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		addr, tc, phase := s.signalAddr, s.signalConfig, s.state.FRP
		s.mu.Unlock()
		switch phase {
		case "ready":
			if tc != nil {
				return fetchServices(ctx, addr, tc)
			}
		case "auth", "conflict", "unreachable":
			return nil, errors.New(frpStates[phase])
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.done:
			return nil, errors.New("连接已停止")
		case <-ticker.C:
		}
	}
}

// Serialize new listeners with shutdown. B checks its allowlist on every
// incoming connection, including manually entered ports.
func (s *session) mapService(dir string, m mapping) (settings, error) {
	if s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.state.Running && !s.state.Stopping && s.addListener != nil {
			m.Enabled = true
			next, err := s.addListener(dir, m)
			if err == nil {
				s.event(fmt.Sprintf("已添加映射，本地 TCP %d → B 端 TCP %d", m.Local, m.Target))
			}
			return next, err
		}
	}
	return settings{}, errors.New("访问端尚未就绪，请稍后重试")
}
