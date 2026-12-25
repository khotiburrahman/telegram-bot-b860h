package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	StateFilePath  = "/tmp/lan_state.db"
	EventsFilePath = "/tmp/lan_events.log"
	MaxEventLines  = 200
)

type Config struct {
	BotToken             string
	AllowedChatIDs       map[int64]bool
	PollTimeout          int
	WatchInterval        time.Duration
	DisconnectGraceCount int
	PingTimeout          time.Duration
	NotifyDisconnect     bool
	NotifyReconnect      bool
	NotifyDhcpConnect    bool
	CommandDir           string
	CmdTimeout           time.Duration
	MaxWorkers           int
	DhcpFifo             string
}

func defaultConfig() Config {
	return Config{
		AllowedChatIDs:       make(map[int64]bool),
		PollTimeout:          25,
		WatchInterval:        10 * time.Second,
		DisconnectGraceCount: 3,
		PingTimeout:          2 * time.Second,
		NotifyDisconnect:     true,
		NotifyReconnect:      true,
		NotifyDhcpConnect:    true,
		CommandDir:           "/etc/telegram-bot/command",
		CmdTimeout:           10 * time.Second,
		MaxWorkers:           2,
		DhcpFifo:             "/var/run/tg-bot-dhcp.fifo",
	}
}

func loadConfig(path string) (Config, error) {
	cfg := defaultConfig()

	f, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.Trim(strings.TrimSpace(parts[1]), `"'`)

		switch key {
		case "TG_BOT_TOKEN":
			cfg.BotToken = val
		case "TG_ALLOWED_CHAT_IDS":
			for _, idStr := range strings.Split(val, ",") {
				idStr = strings.TrimSpace(idStr)
				if idStr == "" {
					continue
				}
				if id, err := strconv.ParseInt(idStr, 10, 64); err == nil {
					cfg.AllowedChatIDs[id] = true
				} else {
					log.Printf("config: chat ID tidak valid: %q", idStr)
				}
			}
		case "TG_POLL_TIMEOUT":
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				cfg.PollTimeout = v
			}
		case "WATCH_INTERVAL":
			if d, err := time.ParseDuration(val); err == nil && d > 0 {
				cfg.WatchInterval = d
			}
		case "DISCONNECT_GRACE_COUNT":
			if v, err := strconv.Atoi(val); err == nil && v >= 1 {
				cfg.DisconnectGraceCount = v
			}
		case "PING_TIMEOUT":
			if d, err := time.ParseDuration(val); err == nil && d > 0 {
				cfg.PingTimeout = d
			}
		case "NOTIFY_DISCONNECT":
			cfg.NotifyDisconnect = strings.EqualFold(val, "true") || val == "1"
		case "NOTIFY_RECONNECT":
			cfg.NotifyReconnect = strings.EqualFold(val, "true") || val == "1"
		case "NOTIFY_DHCP_CONNECT":
			cfg.NotifyDhcpConnect = strings.EqualFold(val, "true") || val == "1"
		case "COMMAND_DIR":
			if val != "" {
				cfg.CommandDir = val
			}
		case "CMD_TIMEOUT":
			if d, err := time.ParseDuration(val); err == nil && d > 0 {
				cfg.CmdTimeout = d
			}
		case "MAX_WORKERS":
			if v, err := strconv.Atoi(val); err == nil && v >= 1 {
				cfg.MaxWorkers = v
			}
		case "DHCP_FIFO":
			if val != "" {
				cfg.DhcpFifo = val
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return cfg, err
	}
	if cfg.BotToken == "" {
		return cfg, fmt.Errorf("TG_BOT_TOKEN wajib diisi di %s", path)
	}
	return cfg, nil
}
