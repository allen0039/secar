// Package telegram provides a small Bot API client with long polling and
// allow-list enforcement. It never logs the bot token or message bodies.
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/fetch"
	"mgb-light/internal/proxy"
)

const maxMessageBytes = 3800

type Fetcher interface {
	Do(context.Context, fetch.Request) (*fetch.Response, error)
}

type Config struct {
	Enabled        bool
	BotToken       string
	ChatID         string
	AllowedUserIDs []string
	BaseURL        string
}

type Client struct {
	fetcher Fetcher
	config  Config
	allowed map[string]bool
}

type Update struct {
	UpdateID int64   `json:"update_id"`
	Message  Message `json:"message"`
}

type Message struct {
	MessageID int64  `json:"message_id"`
	Date      int64  `json:"date"`
	Text      string `json:"text"`
	Chat      Chat   `json:"chat"`
	From      User   `json:"from"`
}

type Chat struct {
	ID int64 `json:"id"`
}

type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type updatesResponse struct {
	OK          bool     `json:"ok"`
	Description string   `json:"description"`
	Result      []Update `json:"result"`
}

func New(fetcher Fetcher, config Config) *Client {
	allowed := make(map[string]bool)
	for _, id := range config.AllowedUserIDs {
		if id = strings.TrimSpace(id); id != "" {
			allowed[id] = true
		}
	}
	if config.BaseURL == "" {
		config.BaseURL = "https://api.telegram.org"
	}
	return &Client{
		fetcher: fetcher, config: config, allowed: allowed,
	}
}

func (c *Client) Configured() bool {
	return c != nil && c.fetcher != nil && strings.TrimSpace(c.config.BotToken) != ""
}

func (c *Client) NotificationsConfigured() bool {
	return c.Configured() && strings.TrimSpace(c.config.ChatID) != ""
}

func (c *Client) Send(ctx context.Context, text string) error {
	if !c.NotificationsConfigured() {
		return errors.New("Telegram bot token and chat id are not configured")
	}
	return c.SendTo(ctx, c.config.ChatID, text)
}

func (c *Client) SendTo(ctx context.Context, chatID, text string) error {
	if !c.Configured() {
		return errors.New("Telegram bot token is not configured")
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return errors.New("Telegram chat id is required")
	}
	text = truncate(text, maxMessageBytes)
	values := url.Values{
		"chat_id":                  {chatID},
		"text":                     {text},
		"disable_web_page_preview": {"true"},
	}
	response, err := c.fetcher.Do(ctx, fetch.Request{
		SourceID: "telegram", Method: http.MethodPost,
		URL:     c.config.BaseURL + "/bot" + c.config.BotToken + "/sendMessage",
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		Body:    []byte(values.Encode()), Purpose: "telegram_send", NoCache: true,
	})
	if err != nil {
		return err
	}
	if response == nil || response.Status != http.StatusOK {
		return errors.New("Telegram sendMessage failed")
	}
	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(response.Body, &result); err != nil {
		return errors.New("Telegram response is invalid")
	}
	if !result.OK {
		return errors.New("Telegram rejected the message")
	}
	return nil
}

func (c *Client) Authorized(message Message) bool {
	if len(c.allowed) == 0 {
		return true
	}
	return c.allowed[strconv.FormatInt(message.From.ID, 10)]
}

func (c *Client) GetUpdates(ctx context.Context, offset int64) ([]Update, error) {
	if !c.Configured() {
		return nil, errors.New("Telegram bot token is not configured")
	}
	values := url.Values{
		"offset":          {strconv.FormatInt(offset, 10)},
		"timeout":         {"20"},
		"allowed_updates": {`["message"]`},
	}
	response, err := c.fetcher.Do(ctx, fetch.Request{
		SourceID: "telegram", Method: http.MethodGet,
		URL:     c.config.BaseURL + "/bot" + c.config.BotToken + "/getUpdates?" + values.Encode(),
		Purpose: "telegram_poll", NoCache: true,
	})
	if err != nil {
		return nil, err
	}
	if response == nil || response.Status != http.StatusOK {
		return nil, errors.New("Telegram getUpdates failed")
	}
	var result updatesResponse
	if err := json.Unmarshal(response.Body, &result); err != nil {
		return nil, errors.New("Telegram updates response is invalid")
	}
	if !result.OK {
		return nil, errors.New("Telegram rejected getUpdates")
	}
	return result.Result, nil
}

// Run long-polls updates until ctx is canceled. Handler errors are returned to
// the chat as a short failure message, but are never logged with message text.
func (c *Client) Run(ctx context.Context, handler func(context.Context, Message) (string, error)) error {
	if !c.Configured() {
		return errors.New("Telegram bot token is not configured")
	}
	var offset int64
	backoff := time.Second
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		updates, err := c.GetUpdates(ctx, offset)
		if err != nil {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		for _, update := range updates {
			if update.UpdateID >= offset {
				offset = update.UpdateID + 1
			}
			message := update.Message
			if strings.TrimSpace(message.Text) == "" {
				continue
			}
			if !c.Authorized(message) {
				_ = c.SendTo(ctx, strconv.FormatInt(message.Chat.ID, 10), "未授权的 Telegram 用户。")
				continue
			}
			reply, handleErr := handler(ctx, message)
			if handleErr != nil {
				// The handler error may contain a magnet/ED2K URL or a
				// credential fragment; redact before sending it back.
				reply = "操作失败：" + proxy.RedactText(handleErr.Error())
			}
			if strings.TrimSpace(reply) != "" {
				if err := c.SendTo(ctx, strconv.FormatInt(message.Chat.ID, 10), reply); err != nil {
					if ctx.Err() != nil {
						return nil
					}
					// A transient send failure (rate limit, network blip) must
					// not stop the polling loop.
					slog.Default().Warn("send Telegram reply failed",
						"error", proxy.RedactText(err.Error()))
				}
			}
		}
	}
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	cut := max - 3
	for cut > 0 && !utf8Boundary(value[cut]) {
		cut--
	}
	return value[:cut] + "..."
}

func utf8Boundary(value byte) bool {
	return value&0xC0 != 0x80
}
