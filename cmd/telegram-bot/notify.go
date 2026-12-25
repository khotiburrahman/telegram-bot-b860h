package main

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

func getActiveUsersMarkdown(tracker *ClientTracker) string {
	snap := tracker.Snapshot()

	type entry struct {
		mac  string
		ip   string
		host string
	}
	var active []entry
	for mac, st := range snap {
		if !st.Connected || st.IP == "" {
			continue
		}
		host := st.Hostname
		if host == "" || host == "*" {
			host = "Unknown"
		}
		active = append(active, entry{mac: mac, ip: st.IP, host: host})
	}

	if len(active) == 0 {
		return "(Tidak ada user aktif lain)\n"
	}

	sort.Slice(active, func(i, j int) bool {
		return active[i].ip < active[j].ip
	})

	var sb strings.Builder
	for _, u := range active {
		sb.WriteString(fmt.Sprintf(
			"🟢 *%s*\n🌐 IP: %s\n🔒 MAC: %s\n-------------------------\n",
			escapeMarkdownV1(u.host), u.ip, u.mac))
	}
	return sb.String()
}

func buildNotifyMessage(tracker *ClientTracker, header, hostname, ip, mac string) string {
	if strings.TrimSpace(hostname) == "" || hostname == "*" {
		hostname = "Unknown Device"
	}
	return fmt.Sprintf(`%s
---------------------------------
📱 *Nama:* %s
🌐 *IP:* %s
🔒 *MAC:* %s

=========================
👥 *User Aktif Saat Ini:*
%s`,
		header,
		escapeMarkdownV1(hostname),
		ip,
		mac,
		getActiveUsersMarkdown(tracker),
	)
}

func broadcastNotify(client *http.Client, cfg Config, tracker *ClientTracker, header, hostname, ip, mac string) {
	msg := buildNotifyMessage(tracker, header, hostname, ip, mac)
	go func() {
		for chatID := range cfg.AllowedChatIDs {
			postSendMessage(client, cfg.BotToken, chatID, msg, "Markdown")
		}
	}()
}
