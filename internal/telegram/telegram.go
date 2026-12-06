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
	MessageID int64     `json:"message_id"`
	Date      int64     `json:"date"`
	Text      string    `json:"text"`
	Caption   string    `json:"caption"`
	Chat      Chat      `json:"chat"`
	From      User      `json:"from"`
	Document  *Document `json:"document,omitempty"`
	// ReplyToMessage is populated when the message replies to another one. It
	// is used to resolve a /import or /cancel confirmation by message id.
	ReplyToMessage *Message `json:"reply_to_message,omitempty"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// Document is a Telegram file attachment. FileName is user-controlled and must
// never be used as a local path.
type Document struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	FileName     string `json:"file_name"`
	MimeType     string `json:"mime_type"`
	FileSize     int64  `json:"file_size"`
}

// File is the getFile result. FilePath is relative to the Bot API file mount.
type File struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	FileSize     int64  `json:"file_size"`
	FilePath     string `json:"file_path"`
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
	_, err := c.SendMessage(ctx, chatID, text, 0)
	return err
}

// SentMessage is the Bot API confirmation for a delivered message. ChatID is
// the server-resolved numeric destination, which may differ from the username
// the caller targeted.
type SentMessage struct {
	MessageID int64
	ChatID    int64
	ChatType  string
}

// SendMessage sends a text message and returns its message id. The id can be
// stored so a later /import reply to that confirmation can be resolved.
func (c *Client) SendMessage(ctx context.Context, chatID, text string, replyToMessageID int64) (int64, error) {
	sent, err := c.SendMessageResult(ctx, chatID, text, replyToMessageID)
	return sent.MessageID, err
}

// SendMessageResult is SendMessage plus the resolved chat identity. Callers
// that must prove where a message landed use the Bot API result, never the
// requested chat id (a username target resolves to a numeric id).
func (c *Client) SendMessageResult(ctx context.Context, chatID, text string, replyToMessageID int64) (SentMessage, error) {
	if !c.Configured() {
		return SentMessage{}, errors.New("Telegram bot token is not configured")
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return SentMessage{}, errors.New("Telegram chat id is required")
	}
	text = truncate(text, maxMessageBytes)
	values := url.Values{
		"chat_id":                  {chatID},
		"text":                     {text},
		"disable_web_page_preview": {"true"},
	}
	if replyToMessageID > 0 {
		values.Set("reply_to_message_id", strconv.FormatInt(replyToMessageID, 10))
		values.Set("allow_sending_without_reply", "true")
	}
	response, err := c.fetcher.Do(ctx, fetch.Request{
		SourceID: "telegram", Method: http.MethodPost,
		URL:     c.config.messageURL("sendMessage"),
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		Body:    []byte(values.Encode()), Purpose: "telegram_send", NoCache: true,
		NoSolver: true, NoRedirect: true,
	})
	if err != nil {
		return SentMessage{}, c.safeError(err)
	}
	if response == nil || response.Status != http.StatusOK {
		return SentMessage{}, errors.New("Telegram sendMessage failed")
	}
	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      struct {
			MessageID int64 `json:"message_id"`
			Chat      Chat  `json:"chat"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body, &result); err != nil {
		return SentMessage{}, errors.New("Telegram response is invalid")
	}
	if !result.OK {
		return SentMessage{}, errors.New("Telegram rejected the message")
	}
	return SentMessage{
		MessageID: result.Result.MessageID,
		ChatID:    result.Result.Chat.ID,
		ChatType:  result.Result.Chat.Type,
	}, nil
}

// GetFile resolves a file_id to a download path. The returned FilePath is not
// a local path and may contain slashes.
func (c *Client) GetFile(ctx context.Context, fileID string) (*File, error) {
	if !c.Configured() {
		return nil, errors.New("Telegram bot token is not configured")
	}
	fileID = strings.TrimSpace(fileID)
	if fileID == "" {
		return nil, errors.New("Telegram file id is required")
	}
	values := url.Values{"file_id": {fileID}}
	response, err := c.fetcher.Do(ctx, fetch.Request{
		SourceID: "telegram", Method: http.MethodGet,
		URL:     c.config.messageURL("getFile") + "?" + values.Encode(),
		Purpose: "telegram_get_file", NoCache: true, NoSolver: true, NoRedirect: true,
	})
	if err != nil {
		return nil, c.safeError(err)
	}
	if response == nil || response.Status != http.StatusOK {
		return nil, errors.New("Telegram getFile failed")
	}
	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      File   `json:"result"`
	}
	if err := json.Unmarshal(response.Body, &result); err != nil {
		return nil, errors.New("Telegram getFile response is invalid")
	}
	if !result.OK || strings.TrimSpace(result.Result.FilePath) == "" {
		return nil, errors.New("Telegram rejected getFile")
	}
	return &result.Result, nil
}

// DownloadFile downloads a getFile result. maxBytes is applied as a per-request
// body limit so a large CSV can be fetched without widening the source default;
// the Bot API token stays out of logs because only generic errors are returned.
func (c *Client) DownloadFile(ctx context.Context, filePath string, maxBytes int64) ([]byte, error) {
	if !c.Configured() {
		return nil, errors.New("Telegram bot token is not configured")
	}
	filePath = strings.TrimSpace(strings.TrimLeft(filePath, "/"))
	if filePath == "" || !safeFilePath(filePath) {
		return nil, errors.New("Telegram file path is invalid")
	}
	request := fetch.Request{
		SourceID: "telegram", Method: http.MethodGet,
		URL:     c.config.fileURL(filePath),
		Purpose: "telegram_file", NoCache: true, NoSolver: true, NoRedirect: true,
	}
	if maxBytes > 0 {
		request.MaxBodyBytes = maxBytes
	}
	response, err := c.fetcher.Do(ctx, request)
	if err != nil {
		return nil, c.safeError(err)
	}
	if response == nil || response.Status != http.StatusOK {
		return nil, errors.New("Telegram file download failed")
	}
	if maxBytes > 0 && int64(len(response.Body)) > maxBytes {
		return nil, errors.New("Telegram file exceeds the configured size limit")
	}
	return response.Body, nil
}

// messageURL builds a bot API method URL. It is unexported so the token is
// never rendered by callers that log request metadata.
func (c Config) messageURL(method string) string {
	return c.BaseURL + "/bot" + c.BotToken + "/" + method
}

func (c Config) fileURL(filePath string) string {
	return c.BaseURL + "/file/bot" + c.BotToken + "/" + filePath
}

func safeFilePath(filePath string) bool {
	if strings.HasPrefix(filePath, "/") {
		return false
	}
	for _, segment := range strings.Split(filePath, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// redactedError keeps the original error reachable for errors.Is/As while its
// rendered text is safe to log or return to an operator.
type redactedError struct {
	message string
	err     error
}

func (e *redactedError) Error() string { return e.message }
func (e *redactedError) Unwrap() error { return e.err }

// safeError scrubs the active Bot API token (including a candidate token used
// by a settings test) from a fetcher error. Bot API tokens sit in the URL path,
// so a transport error that quotes the URL would otherwise leak them.
func (c *Client) safeError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	token := strings.TrimSpace(c.config.BotToken)
	if token != "" {
		for _, variant := range []string{token, url.PathEscape(token), url.QueryEscape(token)} {
			if variant != "" {
				message = strings.ReplaceAll(message, variant, "[redacted]")
			}
		}
	}
	return &redactedError{message: message, err: err}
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
		Purpose: "telegram_poll", NoCache: true, NoSolver: true, NoRedirect: true,
	})
	if err != nil {
		return nil, c.safeError(err)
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
			// Documents (and their captions) carry no text, but they must reach
			// the handler so a forwarded CSV can be recognized. Truly empty
			// service messages are still ignored.
			if strings.TrimSpace(message.Text) == "" &&
				strings.TrimSpace(message.Caption) == "" && message.Document == nil {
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
