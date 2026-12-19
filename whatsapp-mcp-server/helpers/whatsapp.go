package helpers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Message struct {
	Timestamp time.Time `json:"timestamp"`
	Sender    string    `json:"sender"`
	Content   string    `json:"content"`
	IsFromMe  bool      `json:"is_from_me"`
	ChatJID   string    `json:"chat_jid"`
	ID        string    `json:"id"`
	ChatName  string    `json:"chat_name,omitempty"`
	MediaType string    `json:"media_type,omitempty"`
}

type Chat struct {
	JID             string    `json:"jid"`
	Name            string    `json:"name,omitempty"`
	LastMessageTime time.Time `json:"last_message_time,omitempty"`
	LastMessage     string    `json:"last_message,omitempty"`
	LastSender      string    `json:"last_sender,omitempty"`
	LastIsFromMe    bool      `json:"last_is_from_me,omitempty"`
}

func (c *Chat) IsGroup() bool {
	return strings.HasSuffix(c.JID, "@g.us")
}

type Contact struct {
	PhoneNumber string `json:"phone_number"`
	Name        string `json:"name,omitempty"`
	JID         string `json:"jid"`
}

type MessageContext struct {
	Message Message   `json:"message"`
	Before  []Message `json:"before"`
	After   []Message `json:"after"`
}

type ListMessagesParams struct {
	After, Before     string
	SenderPhoneNumber *string
	ChatJid           *string
	Query             *string
	Limit, Page       int
	IncludeContext    bool
	ContextBefore     int
	ContextAfter      int
}

func SendMessage(recipient, message string) (bool, string) {
	if recipient == "" {
		return false, "Recipient must be provided"
	}

	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return false, "Authentication failed: " + err.Error()
	}

	payload := map[string]string{
		"recipient": recipient,
		"message":   message,
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", apiBaseURL+"/send", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return false, "Request error: " + err.Error()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return false, fmt.Sprintf("HTTP %d - %s", resp.StatusCode, string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return false, "Failed to parse response"
	}

	success, _ := result["success"].(bool)
	msg, _ := result["message"].(string)
	if msg == "" {
		msg = "Unknown response"
	}

	return success, msg
}

func SendFile(recipient, mediaPath string) (bool, string) {
	if recipient == "" {
		return false, "Recipient must be provided"
	}
	if mediaPath == "" {
		return false, "Media path must be provided"
	}
	if _, err := os.Stat(mediaPath); os.IsNotExist(err) {
		return false, "Media file not found: " + mediaPath
	}

	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return false, "Authentication failed: " + err.Error()
	}

	payload := map[string]string{
		"recipient":  recipient,
		"media_path": mediaPath,
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", apiBaseURL+"/send", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return false, "Request error: " + err.Error()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return false, fmt.Sprintf("HTTP %d - %s", resp.StatusCode, string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return false, "Failed to parse response"
	}

	success, _ := result["success"].(bool)
	msg, _ := result["message"].(string)
	if msg == "" {
		msg = "Unknown response"
	}

	return success, msg
}

func SendAudioVoiceMessage(recipient, mediaPath string) (bool, string) {
	if recipient == "" {
		return false, "Recipient must be provided"
	}
	if mediaPath == "" {
		return false, "Media path must be provided"
	}
	if _, err := os.Stat(mediaPath); os.IsNotExist(err) {
		return false, "Media file not found: " + mediaPath
	}

	finalPath := mediaPath
	if !strings.HasSuffix(strings.ToLower(mediaPath), ".ogg") {
		converted, err := ConvertToOpusOggTemp(mediaPath)
		if err != nil {
			return false, "Audio conversion failed (ffmpeg required?): " + err.Error()
		}
		finalPath = converted
		defer func(name string) {
			err := os.Remove(name)
			if err != nil {
			}
		}(finalPath)
	}

	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return false, "Authentication failed: " + err.Error()
	}

	payload := map[string]string{
		"recipient":  recipient,
		"media_path": finalPath,
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", apiBaseURL+"/send", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return false, "Request error: " + err.Error()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return false, fmt.Sprintf("HTTP %d - %s", resp.StatusCode, string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return false, "Failed to parse response"
	}

	success, _ := result["success"].(bool)
	msg, _ := result["message"].(string)
	if msg == "" {
		msg = "Unknown response"
	}

	return success, msg
}

func DownloadMedia(messageID, chatJID string) (string, error) {
	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return "", fmt.Errorf("authentication failed: %w", err)
	}

	payload := map[string]string{
		"message_id": messageID,
		"chat_jid":   chatJID,
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", apiBaseURL+"/download", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("HTTP %d - %s", resp.StatusCode, string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	if success, ok := result["success"].(bool); !ok || !success {
		msg, _ := result["message"].(string)
		if msg == "" {
			msg = "Unknown error"
		}
		return "", errors.New(msg)
	}

	path, ok := result["path"].(string)
	if !ok || path == "" {
		return "", errors.New("no path returned")
	}

	log.Printf("Media downloaded: %s", path)
	return path, nil
}

// bridgeResponse is the raw answer of one bridge call. Every HTTP answer is a
// response; only a transport failure surfaces as an error, so callers decide
// how to read a refusal.
type bridgeResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

// bridgeError is a non-2xx answer from the bridge: the status it used, the
// human readable message it sent and, for 429, the wait it asked for.
type bridgeError struct {
	StatusCode int
	Message    string
	RetryAfter time.Duration
}

func (e *bridgeError) Error() string {
	text := fmt.Sprintf("bridge answered %d", e.StatusCode)
	if e.Message != "" {
		text += ": " + e.Message
	}
	if e.RetryAfter > 0 {
		text += fmt.Sprintf(" (retry after %d seconds)", int(e.RetryAfter.Seconds()))
	}
	return text
}

// doBridgeRequest sends one JSON request to the bridge with the shared token
// and base URL. The body of every answer is returned unread by the caller.
func doBridgeRequest(method, path string, payload any) (*bridgeResponse, error) {
	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return nil, fmt.Errorf("authentication failed: %w", err)
	}

	var reqBody io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("failed to encode request: %w", err)
		}
		reqBody = bytes.NewReader(encoded)
	}

	req, err := http.NewRequest(method, apiBaseURL+path, reqBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{Timeout: apiTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	return &bridgeResponse{
		StatusCode: resp.StatusCode,
		Header:     resp.Header,
		Body:       body,
	}, nil
}

// apiError turns a non-2xx answer into the refusal it represents.
func (r *bridgeResponse) apiError() *bridgeError {
	return &bridgeError{
		StatusCode: r.StatusCode,
		Message:    errorMessage(r.Body),
		RetryAfter: retryAfter(r.Header),
	}
}

// errorMessage reads the message field of a bridge error body. Newer endpoints
// answer JSON, older ones plain text; both are passed through.
func errorMessage(body []byte) string {
	var envelope struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		return envelope.Message
	}
	return strings.TrimSpace(string(body))
}

// retryAfter reads the whole-second Retry-After header, zero when absent or
// unusable.
func retryAfter(header http.Header) time.Duration {
	raw := strings.TrimSpace(header.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}
