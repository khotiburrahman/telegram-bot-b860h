package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type ClientState struct {
	IP        string
	Hostname  string
	FailCount int
	Notified  bool
	Connected bool
	LastSeen  time.Time
}

type ClientTracker struct {
	mu      sync.Mutex
	clients map[string]*ClientState
}

func newClientTracker() *ClientTracker {
	return &ClientTracker{clients: make(map[string]*ClientState)}
}

func (t *ClientTracker) Register(mac, ip, hostname string) (isNew, reconnect bool) {
	mac = strings.ToLower(mac)
	t.mu.Lock()
	defer t.mu.Unlock()
	if c, ok := t.clients[mac]; ok {
		wasDisconnected := c.Notified
		c.IP = ip
		if hostname != "" && hostname != "*" {
			c.Hostname = hostname
		}
		c.Notified = false
		c.FailCount = 0
		c.Connected = true
		c.LastSeen = time.Now()
		return false, wasDisconnected
	}
	t.clients[mac] = &ClientState{
		IP:        ip,
		Hostname:  hostname,
		Connected: true,
		LastSeen:  time.Now(),
	}
	return true, false
}

func (t *ClientTracker) UpdateExisting(mac, ip, hostname string) {
	mac = strings.ToLower(mac)
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.clients[mac]
	if !ok {
		return
	}
	c.IP = ip
	if hostname != "" && hostname != "*" {
		c.Hostname = hostname
	}
}

func (t *ClientTracker) RegisterSilent(mac, ip string) {
	mac = strings.ToLower(mac)
	t.mu.Lock()
	defer t.mu.Unlock()
	if c, ok := t.clients[mac]; ok {
		c.IP = ip
		return
	}
	t.clients[mac] = &ClientState{IP: ip, LastSeen: time.Now()}
}

func (t *ClientTracker) Snapshot() map[string]ClientState {
	t.mu.Lock()
	defer t.mu.Unlock()
	snap := make(map[string]ClientState, len(t.clients))
	for mac, c := range t.clients {
		snap[mac] = *c
	}
	return snap
}

func (t *ClientTracker) Get(mac string) (ClientState, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.clients[mac]
	if !ok {
		return ClientState{}, false
	}
	return *c, true
}

func (t *ClientTracker) UpdatePingResult(mac string, ok bool, grace int) (disconnect, reconnect bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, exists := t.clients[mac]
	if !exists {
		return
	}
	if ok {
		c.FailCount = 0
		c.LastSeen = time.Now()
		c.Connected = true
		if c.Notified {
			c.Notified = false
			reconnect = true
		}
		return
	}
	c.FailCount++
	if c.FailCount >= grace && !c.Notified && c.Connected {
		c.Notified = true
		c.Connected = false
		disconnect = true
	}
	return
}

// loadLeaseHostnames melengkapi hostname dari /tmp/dhcp.leases bila belum ada.
func (t *ClientTracker) loadLeaseHostnames() {
	data, err := os.ReadFile("/tmp/dhcp.leases")
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		mac := strings.ToLower(fields[1])
		ip := fields[2]
		host := fields[3]
		if c, ok := t.clients[mac]; ok {
			if (c.Hostname == "" || c.Hostname == "*") && host != "" && host != "*" {
				c.Hostname = host
			}
			if c.IP == "" {
				c.IP = ip
			}
		} else {
			t.clients[mac] = &ClientState{
				IP:       ip,
				Hostname: host,
				LastSeen: time.Now(),
			}
		}
	}
}

// writeStateFile menyimpan snapshot ke /tmp/lan_state.db secara atomik.
// Format: ip|mac|hostname|status|last_seen_epoch
func (t *ClientTracker) writeStateFile() {
	snap := t.Snapshot()
	var sb strings.Builder
	for mac, st := range snap {
		if st.IP == "" {
			continue
		}
		host := st.Hostname
		if host == "" || host == "*" {
			host = "unknown"
		}
		status := "OFFLINE"
		if st.Connected {
			status = "ONLINE"
		}
		sb.WriteString(fmt.Sprintf("%s|%s|%s|%s|%d\n", st.IP, mac, host, status, st.LastSeen.Unix()))
	}
	tmpPath := StateFilePath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(sb.String()), 0644); err != nil {
		log.Printf("[state] gagal tulis %s: %v", tmpPath, err)
		return
	}
	if err := os.Rename(tmpPath, StateFilePath); err != nil {
		log.Printf("[state] gagal rename %s: %v", StateFilePath, err)
	}
}

var eventLogMu sync.Mutex

func appendEventLog(hostname, ip, status string) {
	eventLogMu.Lock()
	defer eventLogMu.Unlock()

	label := hostname
	if strings.TrimSpace(label) == "" || label == "*" || label == "unknown" {
		label = ip
	}
	line := fmt.Sprintf("[%s] %s > %s\n", time.Now().Format("15:04:05"), label, status)

	var lines []string
	if data, err := os.ReadFile(EventsFilePath); err == nil {
		for _, l := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(l) != "" {
				lines = append(lines, l)
			}
		}
	}
	lines = append(lines, strings.TrimSpace(line))
	if len(lines) > MaxEventLines {
		lines = lines[len(lines)-MaxEventLines:]
	}
	out := strings.Join(lines, "\n") + "\n"
	tmpPath := EventsFilePath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(out), 0644); err == nil {
		_ = os.Rename(tmpPath, EventsFilePath)
	}
}

func getReachableClients() map[string]string {
	clients := make(map[string]string)
	data, err := os.ReadFile("/proc/net/arp")
	if err != nil {
		return clients
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if i == 0 || strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[2] == "0x2" && fields[3] != "00:00:00:00:00:00" {
			clients[strings.ToLower(fields[3])] = fields[0]
		}
	}
	return clients
}

func pingHost(ip string, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return exec.CommandContext(ctx, "ping", "-c", "1", ip).Run() == nil
}

func pingSweep(client *http.Client, cfg Config, tracker *ClientTracker) {
	sweep := func() {
		tracker.loadLeaseHostnames()
		for mac, ip := range getReachableClients() {
			tracker.RegisterSilent(mac, ip)
		}

		snap := tracker.Snapshot()
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)

		for mac, state := range snap {
			if state.IP == "" {
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(mac, ip string) {
				defer wg.Done()
				defer func() { <-sem }()

				ok := pingHost(ip, cfg.PingTimeout)
				disc, recon := tracker.UpdatePingResult(mac, ok, cfg.DisconnectGraceCount)

				if disc {
					st, _ := tracker.Get(mac)
					log.Printf("[ping] disconnect: %s (%s)", mac, st.IP)
					appendEventLog(st.Hostname, st.IP, "Offline")
					if cfg.NotifyDisconnect {
						broadcastNotify(client, cfg, tracker, "🔴 *User diskonek* 🔴", st.Hostname, st.IP, mac)
					}
				}
				if recon {
					st, _ := tracker.Get(mac)
					log.Printf("[ping] reconnect: %s (%s)", mac, st.IP)
					appendEventLog(st.Hostname, st.IP, "Online")
					if cfg.NotifyReconnect {
						broadcastNotify(client, cfg, tracker, "♻️ *User reconnect* ♻️", st.Hostname, st.IP, mac)
					}
				}
			}(mac, state.IP)
		}
		wg.Wait()
		tracker.writeStateFile()
	}

	sweep()
	ticker := time.NewTicker(cfg.WatchInterval)
	defer ticker.Stop()
	for range ticker.C {
		sweep()
	}
}
