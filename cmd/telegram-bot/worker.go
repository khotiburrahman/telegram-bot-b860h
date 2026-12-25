package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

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
