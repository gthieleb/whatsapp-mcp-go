package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"whatsapp-bridge/wastate"
)

// TestWebhookTimestampUTC pins the exact wire format the webhook receiver
// expects (RFC 3339 with millisecond precision, UTC).
func TestWebhookTimestampUTC(t *testing.T) {
	ts := time.Date(2026, 12, 18, 21, 34, 48, 603000000, time.UTC)

	require.Equal(t, "2026-12-18T21:34:48.603Z", webhookTimestamp(ts))
}

// TestWebhookTimestampNormalizesZone verifies that a timestamp carrying a
// non-UTC location is converted to UTC, so the receiver always sees Z-suffixed
// values regardless of the bridge host's local time zone.
func TestWebhookTimestampNormalizesZone(t *testing.T) {
	cet := time.FixedZone("CET", 3600)
	ts := time.Date(2026, 12, 18, 22, 34, 48, 603000000, cet)

	require.Equal(t, "2026-12-18T21:34:48.603Z", webhookTimestamp(ts))
}

// TestWebhookTimestampParsesAsRFC3339 proves the receiver's decode step works:
// the emitted string can be read back with time.RFC3339 and yields the same
// instant.
func TestWebhookTimestampParsesAsRFC3339(t *testing.T) {
	ts := time.Date(2026, 12, 18, 21, 34, 48, 603000000, time.UTC)

	parsed, err := time.Parse(time.RFC3339, webhookTimestamp(ts))
	require.NoError(t, err)
	require.True(t, parsed.Equal(ts), "parsed %v, want %v", parsed, ts)
}

// webhookReceiverBody mirrors the consumer's decoding target: the same field
// names, with timestamp as a time.Time. A wire-format regression fails the
// decode here instead of in the other repository.
type webhookReceiverBody struct {
	ChatJID   string    `json:"chat_jid"`
	Sender    string    `json:"sender"`
	Content   string    `json:"content"`
	IsFromMe  bool      `json:"is_from_me"`
	Timestamp time.Time `json:"timestamp"`
	PushName  string    `json:"push_name"`
	IsGroup   bool      `json:"is_group"`
	MessageID string    `json:"message_id"`
	MediaType string    `json:"media_type"`
	Filename  string    `json:"filename"`
}

// TestWebhookPayloadDecodesLikeTheReceiver is the contract test: the generated
// body decodes into the receiver's shape and carries every documented field.
func TestWebhookPayloadDecodesLikeTheReceiver(t *testing.T) {
	ts := time.Date(2026, 12, 18, 21, 34, 48, 603000000, time.UTC)

	body, err := buildWebhookPayload(webhookMessage{
		ChatJID:   "120363021800000001@g.us",
		Sender:    "491700000002",
		Content:   "hello",
		IsFromMe:  false,
		Timestamp: ts,
		PushName:  "Gunnar",
		MessageID: "ABCDEF123456",
		MediaType: "image",
		Filename:  "image_20261218_213448.jpg",
	})
	require.NoError(t, err)

	var decoded webhookReceiverBody
	require.NoError(t, json.Unmarshal(body, &decoded), "the receiver's decode must succeed: %s", body)
	require.True(t, decoded.Timestamp.Equal(ts), "timestamp %v, want %v", decoded.Timestamp, ts)
	require.Equal(t, "120363021800000001@g.us", decoded.ChatJID)
	require.Equal(t, "491700000002", decoded.Sender)
	require.Equal(t, "hello", decoded.Content)
	require.False(t, decoded.IsFromMe)
	require.Equal(t, "Gunnar", decoded.PushName)
	require.True(t, decoded.IsGroup)
	require.Equal(t, "ABCDEF123456", decoded.MessageID)
	require.Equal(t, "image", decoded.MediaType)
	require.Equal(t, "image_20261218_213448.jpg", decoded.Filename)

	// The wire value itself is the readable RFC 3339 form, not Go's default
	// time rendering.
	require.Contains(t, string(body), `"timestamp":"2026-12-18T21:34:48.603Z"`)

	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &raw))
	for _, field := range []string{
		"chat_jid", "sender", "content", "is_from_me", "timestamp",
		"push_name", "is_group", "message_id", "media_type", "filename",
	} {
		require.Contains(t, raw, field, "webhook body must carry %q", field)
	}
}

// TestWebhookPayloadNonUTCSource covers the non-UTC scenario at the payload
// level: the same instant, expressed in UTC.
func TestWebhookPayloadNonUTCSource(t *testing.T) {
	cet := time.FixedZone("CET", 3600)
	ts := time.Date(2026, 12, 18, 22, 34, 48, 603000000, cet)

	body, err := buildWebhookPayload(webhookMessage{MessageID: "id-1", Timestamp: ts})
	require.NoError(t, err)
	require.Contains(t, string(body), `"timestamp":"2026-12-18T21:34:48.603Z"`)

	var decoded webhookReceiverBody
	require.NoError(t, json.Unmarshal(body, &decoded))
	require.True(t, decoded.Timestamp.Equal(ts))
	require.False(t, decoded.IsGroup)
}

// captureSlog redirects the default logger into a buffer for the duration of a
// test, so warning fields can be asserted.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buf
}

// statusSequence is a test receiver that answers the scripted status codes in
// order and counts the requests it saw.
type statusSequence struct {
	statuses []int
	hits     int
}

func (s *statusSequence) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.hits++
	if len(s.statuses) == 0 {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(s.statuses[0])
	s.statuses = s.statuses[1:]
}

// TestDeliverWebhookCountsFailuresAndRecovers proves a 400 is counted and warns
// with status and message id, and a later 200 resets the count.
func TestDeliverWebhookCountsFailuresAndRecovers(t *testing.T) {
	logs := captureSlog(t)
	receiver := &statusSequence{statuses: []int{http.StatusBadRequest, http.StatusOK}}
	server := httptest.NewServer(receiver)
	defer server.Close()

	state := wastate.New()

	deliverWebhook(server.Client(), server.URL, []byte(`{}`), "MSG-400", state)
	require.Equal(t, 1, state.WebhookFailures())
	require.Contains(t, logs.String(), "MSG-400", "the warning must name the message id")
	require.Contains(t, logs.String(), "status=400", "the warning must name the status code")

	deliverWebhook(server.Client(), server.URL, []byte(`{}`), "MSG-200", state)
	require.Equal(t, 0, state.WebhookFailures(), "a 2xx resets the counter")
	require.Equal(t, 2, receiver.hits, "the sender must not retry")
}

// TestDeliverWebhookCountsTransportError covers a receiver that cannot be
// reached: the failure is counted and the warning names the message id.
func TestDeliverWebhookCountsTransportError(t *testing.T) {
	logs := captureSlog(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	url := server.URL
	server.Close() // nothing listens there any more

	state := wastate.New()
	deliverWebhook(&http.Client{Timeout: time.Second}, url, []byte(`{}`), "MSG-TRANSPORT", state)

	require.Equal(t, 1, state.WebhookFailures())
	require.Contains(t, logs.String(), "MSG-TRANSPORT")
}

// TestDeliverWebhookWithoutURLKeepsCount covers the unconfigured webhook: no
// request, and the count stays as it was.
func TestDeliverWebhookWithoutURLKeepsCount(t *testing.T) {
	state := wastate.New()
	state.RecordWebhookFailure()
	state.RecordWebhookFailure()

	deliverWebhook(http.DefaultClient, "", []byte(`{}`), "MSG-NO-URL", state)
	require.Equal(t, 2, state.WebhookFailures())
}

// TestAuthStatusExposesWebhookFailures drives /auth/status through httptest: the
// field goes up on a failed delivery and back to zero on success.
func TestAuthStatusExposesWebhookFailures(t *testing.T) {
	receiver := &statusSequence{statuses: []int{http.StatusBadRequest, http.StatusOK}}
	server := httptest.NewServer(receiver)
	defer server.Close()

	state := wastate.New()
	handler := handleAuthStatus(state)

	failures := func() int {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/auth/status", nil))
		require.Equal(t, http.StatusOK, rec.Code)

		var body struct {
			WebhookFailures int  `json:"webhook_failures"`
			Connected       bool `json:"connected"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body.WebhookFailures
	}

	require.Equal(t, 0, failures())

	deliverWebhook(server.Client(), server.URL, []byte(`{}`), "MSG-1", state)
	require.Equal(t, 1, failures(), "webhook_failures must rise on a failed post")

	deliverWebhook(server.Client(), server.URL, []byte(`{}`), "MSG-2", state)
	require.Equal(t, 0, failures(), "webhook_failures must return to zero on success")
}
