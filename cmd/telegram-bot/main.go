package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ============================================================================
// Config
// ============================================================================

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
		val := strings.TrimSpace(parts[1])
		val = strings.Trim(val, `"'`)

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

// ============================================================================
// Client tracker (state machine ping sweep)
// ============================================================================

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

// ============================================================================
// Telegram helpers
// ============================================================================

type Job struct {
	ChatID int64
	Text   string
}

func deleteWebhook(client *http.Client, token string) error {
	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/deleteWebhook", token)
	resp, err := client.Get(endpoint)
	if err != nil {
		return fmt.Errorf("deleteWebhook request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("deleteWebhook HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return fmt.Errorf("deleteWebhook decode: %w", err)
	}
	if !payload.OK {
		return fmt.Errorf("deleteWebhook gagal: %s", payload.Description)
	}
	log.Printf("deleteWebhook: %s", payload.Description)
	return nil
}

func postSendMessage(client *http.Client, token string, chatID int64, text, parseMode string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if len(text) > 4000 {
		text = text[:4000] + "\n...(terpotong)"
	}

	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", token)
	form := url.Values{}
	form.Set("chat_id", strconv.FormatInt(chatID, 10))
	form.Set("text", text)
	if parseMode != "" {
		form.Set("parse_mode", parseMode)
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewBufferString(form.Encode()))
	if err != nil {
		log.Printf("[send] request error ke chat=%d: %v", chatID, err)
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[send] error ke chat=%d: %v", chatID, err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		log.Printf("[send] HTTP %d ke chat=%d: %s", resp.StatusCode, chatID, strings.TrimSpace(string(body)))
	} else {
		log.Printf("[send] OK ke chat=%d (len=%d, mode=%q)", chatID, len(text), parseMode)
	}
}

func sendMessage(client *http.Client, token string, chatID int64, text string) {
	postSendMessage(client, token, chatID, text, "")
}

// escapeMarkdownV1 meng-escape karakter yang bermakna di Telegram Markdown V1.
func escapeMarkdownV1(s string) string {
	r := strings.NewReplacer(
		`\`, `\\`,
		`*`, `\*`,
		`_`, `\_`,
		"`", "\\`",
		`[`, `\[`,
	)
	return r.Replace(s)
}

// ============================================================================
// Command execution
// ============================================================================

var validCmdName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func runCommandScript(cfg Config, cmdName string, args []string) (string, error) {
	if !validCmdName.MatchString(cmdName) {
		return "", fmt.Errorf("nama perintah tidak valid")
	}
	scriptPath := filepath.Join(cfg.CommandDir, cmdName+".sh")
	info, err := os.Stat(scriptPath)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("perintah /%s tidak ditemukan", cmdName)
	}

	ctx, cancel := context.WithTimeout(context.Background(), cfg.CmdTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{scriptPath}, args...)...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr

	err = cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("perintah /%s timeout (%s)", cmdName, cfg.CmdTimeout)
	}
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return "", fmt.Errorf("gagal menjalankan /%s: %s", cmdName, errMsg)
		}
		return "", fmt.Errorf("gagal menjalankan /%s: %v", cmdName, err)
	}

	result := strings.TrimSpace(out.String())
	if result == "" {
		result = "Selesai."
	}
	return result, nil
}

func startWorkers(client *http.Client, cfg Config, jobs <-chan Job) {
	for i := 0; i < cfg.MaxWorkers; i++ {
		workerID := i
		go func() {
			for job := range jobs {
				fields := strings.Fields(strings.TrimSpace(job.Text))
				if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
					continue
				}
				rawCmd := strings.TrimPrefix(fields[0], "/")
				if idx := strings.Index(rawCmd, "@"); idx != -1 {
					rawCmd = rawCmd[:idx]
				}
				args := fields[1:]
				log.Printf("[worker-%d] eksekusi /%s args=%v chat=%d", workerID, rawCmd, args, job.ChatID)
				output, err := runCommandScript(cfg, rawCmd, args)
				if err != nil {
					log.Printf("[worker-%d] error /%s: %v", workerID, rawCmd, err)
					sendMessage(client, cfg.BotToken, job.ChatID, err.Error())
					continue
				}
				sendMessage(client, cfg.BotToken, job.ChatID, output)
			}
		}()
	}
}

// ============================================================================
// Telegram polling
// ============================================================================

func pollTelegram(client *http.Client, cfg Config, lastUpdateID *int64, jobs chan<- Job) {
	u := fmt.Sprintf(
		"https://api.telegram.org/bot%s/getUpdates?offset=%d&timeout=%d",
		cfg.BotToken, *lastUpdateID+1, cfg.PollTimeout,
	)

	resp, err := client.Get(u)
	if err != nil {
		log.Printf("[poll] GET error: %v", err)
		time.Sleep(3 * time.Second)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		log.Printf("[poll] HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		time.Sleep(2 * time.Second)
		return
	}

	var payload struct {
		OK     bool `json:"ok"`
		Result []struct {
			UpdateID int64 `json:"update_id"`
			Message  *struct {
				Text string `json:"text"`
				Chat struct {
					ID int64 `json:"id"`
				} `json:"chat"`
			} `json:"message"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		log.Printf("[poll] decode error: %v", err)
		time.Sleep(2 * time.Second)
		return
	}
	if !payload.OK {
		log.Printf("[poll] respons OK=false dari Telegram")
		time.Sleep(2 * time.Second)
		return
	}

	for _, item := range payload.Result {
		if item.UpdateID > *lastUpdateID {
			*lastUpdateID = item.UpdateID
		}
		if item.Message == nil || item.Message.Text == "" {
			continue
		}
		chatID := item.Message.Chat.ID
		log.Printf("[poll] pesan dari chat=%d: %q", chatID, item.Message.Text)
		if len(cfg.AllowedChatIDs) > 0 && !cfg.AllowedChatIDs[chatID] {
			log.Printf("[poll] chat %d ditolak (tidak di whitelist)", chatID)
			continue
		}
		select {
		case jobs <- Job{ChatID: chatID, Text: item.Message.Text}:
		default:
			log.Printf("[poll] antrean penuh, notifikasi ke chat=%d", chatID)
			go sendMessage(client, cfg.BotToken, chatID, "Antrean perintah penuh, coba sesaat lagi.")
		}
	}
}

// ============================================================================
// Notifikasi berformat (sama dengan script hotplug)
// ============================================================================

// getActiveUsersMarkdown membaca /var/dhcp.leases, verifikasi tiap entry via ping + ARP,
// lalu kembalikan daftar user aktif dalam format Markdown (di-escape).
func getActiveUsersMarkdown(pingTimeout time.Duration) string {
	data, err := os.ReadFile("/var/dhcp.leases")
	if err != nil {
		return "(Tidak ada user aktif lain)\n"
	}

	type lease struct{ mac, ip, host string }
	var leases []lease
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		leases = append(leases, lease{mac: fields[1], ip: fields[2], host: fields[3]})
	}
	if len(leases) == 0 {
		return "(Tidak ada user aktif lain)\n"
	}

	var sb strings.Builder
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for _, l := range leases {
		wg.Add(1)
		sem <- struct{}{}
		go func(l lease) {
			defer wg.Done()
			defer func() { <-sem }()

			// Refresh ARP entry
			ctx, cancel := context.WithTimeout(context.Background(), pingTimeout)
			exec.CommandContext(ctx, "ping", "-c", "1", l.ip).Run()
			cancel()

			// Cek status ARP
			out, _ := exec.Command("ip", "neigh", "show", "to", l.ip).Output()
			s := string(out)
			if !strings.Contains(s, "REACHABLE") && !strings.Contains(s, "DELAY") {
				return
			}

			host := l.host
			if host == "" || host == "*" {
				host = "Unknown"
			}
			mu.Lock()
			sb.WriteString(fmt.Sprintf(
				"🟢 *%s*\n🌐 IP: %s\n🔒 MAC: %s\n-------------------------\n",
				escapeMarkdownV1(host), l.ip, l.mac))
			mu.Unlock()
		}(l)
	}
	wg.Wait()

	if sb.Len() == 0 {
		return "(Tidak ada user aktif lain)\n"
	}
	return sb.String()
}

// buildNotifyMessage menyusun pesan dengan format identik dengan script hotplug Anda.
func buildNotifyMessage(header, hostname, ip, mac string, pingTimeout time.Duration) string {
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
		getActiveUsersMarkdown(pingTimeout),
	)
}

// broadcastNotify membangun pesan lengkap dan mengirim ke semua chat whitelist
// di goroutine terpisah agar tidak memblok alur utama.
func broadcastNotify(client *http.Client, cfg Config, header, hostname, ip, mac string) {
	go func() {
		msg := buildNotifyMessage(header, hostname, ip, mac, cfg.PingTimeout)
		for chatID := range cfg.AllowedChatIDs {
			postSendMessage(client, cfg.BotToken, chatID, msg, "Markdown")
		}
	}()
}

// ============================================================================
// Ping sweep
// ============================================================================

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
		arpNow := getReachableClients()
		for mac, ip := range arpNow {
			tracker.RegisterSilent(mac, ip)
		}

		snap := tracker.Snapshot()
		log.Printf("[ping] sweep: %d client(s), %d dari ARP", len(snap), len(arpNow))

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

				if disc && cfg.NotifyDisconnect {
					st, _ := tracker.Get(mac)
					log.Printf("[ping] disconnect: %s (%s)", mac, st.IP)
					broadcastNotify(client, cfg, "🔴 *User diskonek* 🔴", st.Hostname, st.IP, mac)
				}
				if recon && cfg.NotifyReconnect {
					st, _ := tracker.Get(mac)
					log.Printf("[ping] reconnect: %s (%s)", mac, st.IP)
					broadcastNotify(client, cfg, "♻️ *User reconnect* ♻️", st.Hostname, st.IP, mac)
				}
			}(mac, state.IP)
		}
		wg.Wait()
	}

	sweep()
	ticker := time.NewTicker(cfg.WatchInterval)
	defer ticker.Stop()
	for range ticker.C {
		sweep()
	}
}

// ============================================================================
// DHCP hotplug watcher
// ============================================================================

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
			log.Printf("[dhcp] format tidak valid: %q", line)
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
			if recon && cfg.NotifyReconnect {
				log.Printf("[dhcp] reconnect: %s (%s)", ev.MAC, ev.IP)
				broadcastNotify(client, cfg, "♻️ *User reconnect* ♻️", ev.Hostname, ev.IP, ev.MAC)
			} else if isNew && cfg.NotifyDhcpConnect {
				log.Printf("[dhcp] client baru: %s (%s)", ev.MAC, ev.IP)
				broadcastNotify(client, cfg, "⚠️ *User baru konek* ⚠️", ev.Hostname, ev.IP, ev.MAC)
			}
		case "update":
			tracker.UpdateExisting(ev.MAC, ev.IP, ev.Hostname)
		case "remove", "old":
			log.Printf("[dhcp] %s: %s (%s) — ping akan verifikasi", ev.Action, ev.MAC, ev.IP)
		}
	}
	if err := scanner.Err(); err != nil {
		log.Printf("[dhcp] scanner error: %v", err)
	}
}

// ============================================================================
// main
// ============================================================================

func main() {
	if runtime.GOMAXPROCS(0) > 2 {
		runtime.GOMAXPROCS(2)
	}

	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[tg-bot] ")

	confPath := "/etc/telegram-bot/config.env"
	if len(os.Args) > 1 && os.Args[1] != "" {
		confPath = os.Args[1]
	}

	cfg, err := loadConfig(confPath)
	if err != nil {
		log.Fatalf("Gagal memuat konfigurasi: %v", err)
	}

	if _, err := exec.LookPath("ping"); err != nil {
		log.Fatal("binary 'ping' tidak ditemukan di PATH — dibutuhkan untuk deteksi disconnect")
	}
	if _, err := exec.LookPath("ip"); err != nil {
		log.Println("PERINGATAN: binary 'ip' tidak ditemukan — daftar user aktif mungkin kosong")
	}

	httpClient := &http.Client{
		Timeout: time.Duration(cfg.PollTimeout+10) * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:       10,
			IdleConnTimeout:    60 * time.Second,
			DisableCompression: false,
		},
	}

	log.Printf("config: pollTimeout=%ds watch=%s grace=%d pingTimeout=%s",
		cfg.PollTimeout, cfg.WatchInterval, cfg.DisconnectGraceCount, cfg.PingTimeout)
	log.Printf("notify: disconnect=%v reconnect=%v dhcpConnect=%v",
		cfg.NotifyDisconnect, cfg.NotifyReconnect, cfg.NotifyDhcpConnect)
	log.Printf("dhcp: fifo=%s cmdDir=%s workers=%d",
		cfg.DhcpFifo, cfg.CommandDir, cfg.MaxWorkers)

	if len(cfg.AllowedChatIDs) == 0 {
		log.Println("PERINGATAN: TG_ALLOWED_CHAT_IDS kosong — bot merespon SEMUA chat & notifikasi tidak terkirim")
	} else {
		for id := range cfg.AllowedChatIDs {
			log.Printf("allowed chat ID: %d", id)
		}
	}

	if info, err := os.Stat(cfg.CommandDir); err != nil {
		log.Printf("PERINGATAN: COMMAND_DIR %s tidak dapat diakses: %v", cfg.CommandDir, err)
	} else if !info.IsDir() {
		log.Printf("PERINGATAN: COMMAND_DIR %s bukan direktori", cfg.CommandDir)
	}

	if err := deleteWebhook(httpClient, cfg.BotToken); err != nil {
		log.Printf("PERINGATAN: %v — bot mungkin tidak bisa menerima pesan", err)
	}

	tracker := newClientTracker()

	jobs := make(chan Job, 32)
	startWorkers(httpClient, cfg, jobs)

	var lastUpdateID int64
	go func() {
		for {
			pollTelegram(httpClient, cfg, &lastUpdateID, jobs)
		}
	}()

	go pingSweep(httpClient, cfg, tracker)
	go watchDhcpEvents(httpClient, cfg, tracker)

	log.Println("bot siap, menunggu pesan...")
	select {}
}