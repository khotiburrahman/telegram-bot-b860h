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
	"time"
)

type Config struct {
	BotToken             string
	AllowedChatIDs       map[int64]bool
	PollTimeout          int
	WatchInterval        time.Duration
	DisconnectGraceCount int
	NotifyDisconnect     bool
	CommandDir           string
	CmdTimeout           time.Duration
	MaxWorkers           int
}

type Job struct {
	ChatID int64
	Text   string
}

var validCmdName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func defaultConfig() Config {
	return Config{
		AllowedChatIDs:       make(map[int64]bool),
		PollTimeout:          25,
		WatchInterval:        1 * time.Second,
		DisconnectGraceCount: 2,
		NotifyDisconnect:     true,
		CommandDir:           "/etc/telegram-bot/command",
		CmdTimeout:           10 * time.Second,
		MaxWorkers:           2,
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
			} else {
				log.Printf("config: TG_POLL_TIMEOUT tidak valid: %q", val)
			}
		case "WATCH_INTERVAL":
			if d, err := time.ParseDuration(val); err == nil && d > 0 {
				cfg.WatchInterval = d
			} else {
				log.Printf("config: WATCH_INTERVAL tidak valid: %q", val)
			}
		case "DISCONNECT_GRACE_COUNT":
			if v, err := strconv.Atoi(val); err == nil && v >= 1 {
				cfg.DisconnectGraceCount = v
			} else {
				log.Printf("config: DISCONNECT_GRACE_COUNT tidak valid: %q", val)
			}
		case "NOTIFY_DISCONNECT":
			cfg.NotifyDisconnect = strings.EqualFold(val, "true") || val == "1"
		case "COMMAND_DIR":
			if val != "" {
				cfg.CommandDir = val
			}
		case "CMD_TIMEOUT":
			if d, err := time.ParseDuration(val); err == nil && d > 0 {
				cfg.CmdTimeout = d
			} else {
				log.Printf("config: CMD_TIMEOUT tidak valid: %q", val)
			}
		case "MAX_WORKERS":
			if v, err := strconv.Atoi(val); err == nil && v >= 1 {
				cfg.MaxWorkers = v
			} else {
				log.Printf("config: MAX_WORKERS tidak valid: %q", val)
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

// deleteWebhook menghapus webhook agar getUpdates (long polling) bisa dipakai.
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

func sendMessage(client *http.Client, token string, chatID int64, text string) {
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
		log.Printf("[send] OK ke chat=%d (len=%d)", chatID, len(text))
	}
}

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
	var out bytes.Buffer
	var stderr bytes.Buffer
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

				log.Printf("[worker-%d] eksekusi /%s args=%v dari chat=%d",
					workerID, rawCmd, args, job.ChatID)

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

func pollTelegram(client *http.Client, cfg Config, lastUpdateID *int64, jobs chan<- Job) {
	u := fmt.Sprintf(
		"https://api.telegram.org/bot%s/getUpdates?offset=%d&timeout=%d",
		cfg.BotToken,
		*lastUpdateID+1,
		cfg.PollTimeout,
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
		// fields[0]=IP, fields[2]=Flags (0x2 = reachable), fields[3]=MAC
		if len(fields) >= 4 && fields[2] == "0x2" && fields[3] != "00:00:00:00:00:00" {
			clients[strings.ToLower(fields[3])] = fields[0]
		}
	}
	return clients
}

func broadcastDisconnect(client *http.Client, cfg Config, msg string) {
	if !cfg.NotifyDisconnect {
		return
	}
	for chatID := range cfg.AllowedChatIDs {
		go sendMessage(client, cfg.BotToken, chatID, msg)
	}
}

func watchDisconnects(client *http.Client, cfg Config) {
	known := getReachableClients()
	missing := make(map[string]int)

	log.Printf("[watch] mulai monitoring, %d client terdeteksi", len(known))

	ticker := time.NewTicker(cfg.WatchInterval)
	defer ticker.Stop()

	for range ticker.C {
		current := getReachableClients()

		for mac, ip := range known {
			if _, ok := current[mac]; !ok {
				missing[mac]++
				if missing[mac] >= cfg.DisconnectGraceCount {
					delete(known, mac)
					delete(missing, mac)
					msg := fmt.Sprintf("User disconnect terdeteksi\nMAC: %s\nIP: %s", mac, ip)
					log.Printf("[watch] disconnect: %s (%s)", mac, ip)
					broadcastDisconnect(client, cfg, msg)
				}
			} else {
				missing[mac] = 0
				known[mac] = current[mac]
			}
		}

		for mac, ip := range current {
			if _, ok := known[mac]; !ok {
				log.Printf("[watch] client baru: %s (%s)", mac, ip)
			}
			known[mac] = ip
			missing[mac] = 0
		}
	}
}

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

	httpClient := &http.Client{
		Timeout: time.Duration(cfg.PollTimeout+10) * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:       10,
			IdleConnTimeout:    60 * time.Second,
			DisableCompression: false,
		},
	}

	log.Printf("config: pollTimeout=%ds watchInterval=%s grace=%d notify=%v cmdDir=%s cmdTimeout=%s workers=%d",
		cfg.PollTimeout, cfg.WatchInterval, cfg.DisconnectGraceCount, cfg.NotifyDisconnect,
		cfg.CommandDir, cfg.CmdTimeout, cfg.MaxWorkers)

	if len(cfg.AllowedChatIDs) == 0 {
		log.Println("PERINGATAN: TG_ALLOWED_CHAT_IDS kosong — bot akan merespon SEMUA chat dan notifikasi disconnect tidak akan terkirim")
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

	// Pastikan webhook nonaktif agar getUpdates bisa dipakai.
	if err := deleteWebhook(httpClient, cfg.BotToken); err != nil {
		log.Printf("PERINGATAN: %v — bot mungkin tidak bisa menerima pesan", err)
	}

	jobs := make(chan Job, 32)
	startWorkers(httpClient, cfg, jobs)

	var lastUpdateID int64
	go func() {
		for {
			pollTelegram(httpClient, cfg, &lastUpdateID, jobs)
		}
	}()

	go watchDisconnects(httpClient, cfg)

	log.Println("bot siap, menunggu pesan...")
	select {}
}