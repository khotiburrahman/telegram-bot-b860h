package main

import (
	"bufio"
	"log"
	"net/http"
	"os"
	"strings"
	"syscall"
)

type DhcpEvent struct {
	Action   string
	MAC      string
	IP       string
	Hostname string
}

func watchDhcpEvents(client *http.Client, cfg Config, tracker *ClientTracker) {
	if _, err := os.Stat(cfg.DhcpFifo); err != nil {
		if mkerr := syscall.Mkfifo(cfg.DhcpFifo, 0644); mkerr != nil {
			log.Printf("[dhcp] gagal buat FIFO %s: %v — watcher DHCP nonaktif", cfg.DhcpFifo, mkerr)
			return
		}
		log.Printf("[dhcp] FIFO dibuat: %s", cfg.DhcpFifo)
	}

	f, err := os.OpenFile(cfg.DhcpFifo, os.O_RDWR, 0644)
	if err != nil {
		log.Printf("[dhcp] gagal buka FIFO %s: %v — watcher DHCP nonaktif", cfg.DhcpFifo, err)
		return
	}
	defer f.Close()

	log.Printf("[dhcp] mendengarkan event di %s", cfg.DhcpFifo)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) < 4 {
			continue
		}
		ev := DhcpEvent{
			Action:   strings.ToLower(parts[0]),
			MAC:      strings.ToLower(parts[1]),
			IP:       parts[2],
			Hostname: parts[3],
		}
		log.Printf("[dhcp] event: action=%s mac=%s ip=%s host=%s",
			ev.Action, ev.MAC, ev.IP, ev.Hostname)

		switch ev.Action {
		case "add":
			isNew, recon := tracker.Register(ev.MAC, ev.IP, ev.Hostname)
			tracker.writeStateFile()
			if recon {
				appendEventLog(ev.Hostname, ev.IP, "Online")
				if cfg.NotifyReconnect {
					broadcastNotify(client, cfg, tracker, "♻️ *User reconnect* ♻️", ev.Hostname, ev.IP, ev.MAC)
				}
			} else if isNew {
				appendEventLog(ev.Hostname, ev.IP, "Online")
				if cfg.NotifyDhcpConnect {
					broadcastNotify(client, cfg, tracker, "⚠️ *User baru konek* ⚠️", ev.Hostname, ev.IP, ev.MAC)
				}
			}
		case "update":
			tracker.UpdateExisting(ev.MAC, ev.IP, ev.Hostname)
			tracker.writeStateFile()
		case "remove", "old":
			log.Printf("[dhcp] %s: %s (%s) — ping akan verifikasi", ev.Action, ev.MAC, ev.IP)
		}
	}
	if err := scanner.Err(); err != nil {
		log.Printf("[dhcp] scanner error: %v", err)
	}
}
