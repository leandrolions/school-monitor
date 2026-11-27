package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"school-monitor/internal/adapters/httpapi"
)

type Client struct {
	token, chatID string
	http          *http.Client
}

func New(token, chatID string, client *http.Client) *Client {
	return &Client{token: token, chatID: chatID, http: client}
}
func (c *Client) Send(ctx context.Context, body string) error {
	for _, chunk := range splitText(body, 3500) {
		b, _ := json.Marshal(map[string]string{"chat_id": c.chatID, "text": chunk})
		raw, err := httpapi.Post(ctx, c.http, "https://api.telegram.org/bot"+c.token+"/sendMessage", "", b)
		if err != nil {
			return err
		}
		var result struct {
			OK bool `json:"ok"`
		}
		if json.Unmarshal(raw, &result) != nil || !result.OK {
			return fmt.Errorf("Telegram did not confirm delivery")
		}
	}
	return nil
}
func splitText(s string, n int) []string {
	r := []rune(s)
	out := []string{}
	for len(r) > n {
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	if len(r) > 0 {
		out = append(out, string(r))
	}
	return out
}
