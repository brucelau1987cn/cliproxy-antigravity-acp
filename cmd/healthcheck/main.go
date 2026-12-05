package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
)

func check(base, tokenFile string) error {
	token, err := os.ReadFile(tokenFile)
	if err != nil {
		return err
	}
	req, err := http.NewRequest("GET", strings.TrimRight(base, "/")+"/healthz", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	c := &http.Client{Timeout: 4 * time.Second}
	response, err := c.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var status struct {
		Status string `json:"status"`
	}
	if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&status) != nil || status.Status != "ok" {
		return errors.New("bridge unhealthy")
	}
	return nil
}

func main() {
	tokenFile := os.Getenv("BRIDGE_TOKEN_FILE")
	if tokenFile == "" {
		tokenFile = "/run/acp-token"
	}
	if check("http://127.0.0.1:8328", tokenFile) != nil {
		os.Exit(1)
	}
}
