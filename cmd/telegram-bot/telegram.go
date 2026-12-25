package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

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
	}
}

func sendMessage(client *http.Client, token string, chatID int64, text string) {
	postSendMessage(client, token, chatID, text, "")
}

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
		if len(cfg.AllowedChatIDs) > 0 && !cfg.AllowedChatIDs[chatID] {
			log.Printf("[poll] chat %d ditolak (tidak di whitelist)", chatID)
			continue
		}
		select {
		case jobs <- Job{ChatID: chatID, Text: item.Message.Text}:
		default:
			go sendMessage(client, cfg.BotToken, chatID, "Antrean perintah penuh, coba sesaat lagi.")
		}
	}
}
