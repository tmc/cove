package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultDHCPDLeasesPath     = "/var/db/dhcpd_leases"
	windowsVZGuestIPFileName   = "windows-guest-ip"
	windowsVZGuestIPEnv        = "COVE_WINDOWS_VZ_GUEST_IP"
	windowsVZDiscoveryCacheTTL = 30 * time.Second
)

type dhcpLeaseEntry struct {
	Name      string
	IP        string
	HWAddress string
	LeaseEnd  time.Time
}

func normalizeMACAddress(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	if idx := strings.IndexByte(s, ','); idx >= 0 {
		s = s[idx+1:]
	}
	parts := strings.Split(s, ":")
	if len(parts) != 6 {
		return ""
	}
	var out [6]string
	for i, part := range parts {
		if part == "" || len(part) > 2 {
			return ""
		}
		v, err := strconv.ParseUint(part, 16, 8)
		if err != nil {
			return ""
		}
		out[i] = fmt.Sprintf("%02x", v)
	}
	return strings.Join(out[:], ":")
}

func parseDHCPDLeases(r io.Reader) ([]dhcpLeaseEntry, error) {
	var leases []dhcpLeaseEntry
	var cur *dhcpLeaseEntry
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		case line == "{":
			cur = &dhcpLeaseEntry{}
		case line == "}":
			if cur != nil {
				if cur.IP != "" && cur.HWAddress != "" {
					leases = append(leases, *cur)
				}
				cur = nil
			}
		case cur != nil:
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			switch k {
			case "name":
				cur.Name = v
			case "ip_address":
				if ip := net.ParseIP(v); ip != nil && ip.To4() != nil {
					cur.IP = ip.To4().String()
				}
			case "hw_address":
				cur.HWAddress = normalizeMACAddress(v)
			case "lease":
				if secs, err := strconv.ParseInt(v, 0, 64); err == nil && secs > 0 {
					cur.LeaseEnd = time.Unix(secs, 0).UTC()
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan dhcpd leases: %w", err)
	}
	return leases, nil
}

func selectBestLeaseForMAC(leases []dhcpLeaseEntry, mac string, now time.Time) (string, bool) {
	want := normalizeMACAddress(mac)
	if want == "" {
		return "", false
	}
	var bestActive *dhcpLeaseEntry
	var bestFallback *dhcpLeaseEntry
	for i := range leases {
		e := &leases[i]
		if e.HWAddress != want || e.IP == "" {
			continue
		}
		if e.LeaseEnd.IsZero() || !e.LeaseEnd.Before(now) {
			if bestActive == nil || e.LeaseEnd.After(bestActive.LeaseEnd) {
				bestActive = e
			}
			continue
		}
		if bestFallback == nil || e.LeaseEnd.After(bestFallback.LeaseEnd) {
			bestFallback = e
		}
	}
	if bestActive != nil {
		return bestActive.IP, true
	}
	if bestFallback != nil {
		return bestFallback.IP, true
	}
	return "", false
}

type windowsVZGuestResolver struct {
	mu        sync.Mutex
	leasePath string
	now       func() time.Time
	cacheTTL  time.Duration

	cachedIP string
	cachedAt time.Time
}

func (r *windowsVZGuestResolver) currentTime() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *windowsVZGuestResolver) leasesFilePath() string {
	if r.leasePath != "" {
		return r.leasePath
	}
	return defaultDHCPDLeasesPath
}

func (r *windowsVZGuestResolver) ttl() time.Duration {
	if r.cacheTTL > 0 {
		return r.cacheTTL
	}
	return windowsVZDiscoveryCacheTTL
}

func (r *windowsVZGuestResolver) Invalidate() {
	r.mu.Lock()
	r.cachedIP = ""
	r.cachedAt = time.Time{}
	r.mu.Unlock()
}

func (r *windowsVZGuestResolver) RecordSuccess(vmDir, ip string) {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return
	}
	norm := parsed.String()
	r.mu.Lock()
	r.cachedIP = norm
	r.cachedAt = r.currentTime()
	r.mu.Unlock()
	if strings.TrimSpace(vmDir) != "" {
		_ = os.WriteFile(filepath.Join(vmDir, windowsVZGuestIPFileName), []byte(norm+"\n"), 0600)
	}
}

func (r *windowsVZGuestResolver) Resolve(vmDir string) (string, error) {
	if envIP := strings.TrimSpace(os.Getenv(windowsVZGuestIPEnv)); envIP != "" {
		parsed := net.ParseIP(envIP)
		if parsed == nil {
			return "", fmt.Errorf("invalid %s %q", windowsVZGuestIPEnv, envIP)
		}
		return parsed.String(), nil
	}

	now := r.currentTime()
	r.mu.Lock()
	if r.cachedIP != "" && now.Sub(r.cachedAt) < r.ttl() {
		ip := r.cachedIP
		r.mu.Unlock()
		return ip, nil
	}
	r.mu.Unlock()

	var mac string
	if strings.TrimSpace(vmDir) != "" {
		if data, err := os.ReadFile(filepath.Join(vmDir, "mac.address")); err == nil {
			mac = normalizeMACAddress(string(data))
		}
	}

	var leaseErr error
	if mac != "" {
		f, err := os.Open(r.leasesFilePath())
		if err != nil {
			leaseErr = err
		} else {
			leases, parseErr := parseDHCPDLeases(f)
			f.Close()
			if parseErr != nil {
				leaseErr = parseErr
			} else if ip, ok := selectBestLeaseForMAC(leases, mac, now); ok {
				r.mu.Lock()
				r.cachedIP = ip
				r.cachedAt = now
				r.mu.Unlock()
				return ip, nil
			}
		}
	}

	if strings.TrimSpace(vmDir) != "" {
		if data, err := os.ReadFile(filepath.Join(vmDir, windowsVZGuestIPFileName)); err == nil {
			if parsed := net.ParseIP(strings.TrimSpace(string(data))); parsed != nil {
				ip := parsed.String()
				r.mu.Lock()
				r.cachedIP = ip
				r.cachedAt = now
				r.mu.Unlock()
				return ip, nil
			}
		}
	}

	if mac == "" {
		return "", fmt.Errorf("discover windows vz guest IP: mac.address missing in %s (set %s to override)", vmDir, windowsVZGuestIPEnv)
	}
	if leaseErr != nil && !errors.Is(leaseErr, os.ErrNotExist) {
		return "", fmt.Errorf("discover windows vz guest IP for mac %s: %w", mac, leaseErr)
	}
	return "", fmt.Errorf("discover windows vz guest IP: no DHCP lease for mac %s in %s (guest may still be booting or lacks NetKVM networking)", mac, r.leasesFilePath())
}
