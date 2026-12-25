package main

import (
	"log"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"
)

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
		log.Fatal("binary 'ping' tidak ditemukan di PATH")
	}

	httpClient := &http.Client{
		Timeout: time.Duration(cfg.PollTimeout+10) * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:    10,
			IdleConnTimeout: 60 * time.Second,
		},
	}

	log.Printf("config: pollTimeout=%ds watch=%s grace=%d pingTimeout=%s",
		cfg.PollTimeout, cfg.WatchInterval, cfg.DisconnectGraceCount, cfg.PingTimeout)

	if len(cfg.AllowedChatIDs) == 0 {
		log.Println("PERINGATAN: TG_ALLOWED_CHAT_IDS kosong")
	}

	if err := deleteWebhook(httpClient, cfg.BotToken); err != nil {
		log.Printf("PERINGATAN: %v", err)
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
