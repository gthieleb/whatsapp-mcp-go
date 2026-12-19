package helpers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testGroupJID is a group JID in WhatsApp's shape.
const testGroupJID = "120363012345678901@g.us"

// bridgeCall is one request the fake bridge received, without the token call.
type bridgeCall struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

// fakeBridge answers the bridge endpoints a test needs and records what it was
// asked. It signs its own token so the auth helper can cache it.
type fakeBridge struct {
	mu     sync.Mutex
	routes map[string]http.HandlerFunc
	calls  []bridgeCall
	logins int
	token  string
}

func newFakeBridge(t *testing.T) *fakeBridge {
	t.Helper()
	return &fakeBridge{
		routes: map[string]http.HandlerFunc{},
		token:  signedTestToken(t),
	}
}

// route registers one answer under "METHOD path".
func (f *fakeBridge) route(method, path string, handler http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[method+" "+path] = handler
}

// start serves the fake, points the helpers at it and restores the previous
// package state when the test ends.
func (f *fakeBridge) start(t *testing.T) {
	t.Helper()

	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	previousBaseURL := apiBaseURL
	previousAPIKey := apiKey
	previousToken := jwtToken
	previousExpiry := tokenExpiresAt

	apiBaseURL = srv.URL + "/api"
	apiKey = "test-api-key"
	jwtToken = ""
	tokenExpiresAt = time.Time{}

	t.Cleanup(func() {
		apiBaseURL = previousBaseURL
		apiKey = previousAPIKey
		jwtToken = previousToken
		tokenExpiresAt = previousExpiry
	})
}

func (f *fakeBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	if r.Method == http.MethodPost && r.URL.Path == "/auth/login" {
		f.mu.Lock()
		f.logins++
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"token": f.token})
		return
	}

	f.mu.Lock()
	f.calls = append(f.calls, bridgeCall{
		Method: r.Method,
		Path:   r.URL.Path,
		Header: r.Header.Clone(),
		Body:   body,
	})
	handler := f.routes[r.Method+" "+r.URL.Path]
	f.mu.Unlock()

	if handler == nil {
		http.Error(w, "no fake route for "+r.Method+" "+r.URL.Path, http.StatusInternalServerError)
		return
	}
	handler(w, r)
}

func (f *fakeBridge) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeBridge) call(t *testing.T, index int) bridgeCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if index >= len(f.calls) {
		t.Fatalf("bridge received %d calls, wanted call %d", len(f.calls), index)
	}
	return f.calls[index]
}

func (f *fakeBridge) lastCall(t *testing.T) bridgeCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatalf("bridge received no call")
	}
	return f.calls[len(f.calls)-1]
}

// signedTestToken returns a token with a future expiry, so the auth helper
// reuses it instead of asking again.
func signedTestToken(t *testing.T) string {
	t.Helper()
	claims := jwt.MapClaims{"exp": time.Now().Add(time.Hour).Unix()}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("test-secret"))
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}
	return signed
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// toolText returns the text content of a tool result.
func toolText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if result == nil || len(result.Content) == 0 {
		t.Fatalf("tool result has no content")
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("tool result content is %T, want *mcp.TextContent", result.Content[0])
	}
	return text.Text
}

func groupDetailBody() map[string]any {
	return map[string]any{
		"success":       true,
		"jid":           testGroupJID,
		"name":          "Family",
		"description":   "Weekly sync",
		"announce":      true,
		"locked":        false,
		"join_approval": true,
		"ephemeral":     86400,
		"participants": []map[string]any{
			{
				"jid":          "491700000001@s.whatsapp.net",
				"phone_number": "491700000001",
				"role":         "admin",
				"is_self":      true,
			},
			{
				"jid":  "491700000002@s.whatsapp.net",
				"role": "member",
			},
		},
	}
}

func TestGetGroupReturnsSettingsAndParticipants(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodGet, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, groupDetailBody())
	})
	bridge.start(t)

	info, err := GetGroup(testGroupJID)
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}

	if info.JID != testGroupJID {
		t.Errorf("JID = %q, want %q", info.JID, testGroupJID)
	}
	if info.Name != "Family" {
		t.Errorf("Name = %q, want %q", info.Name, "Family")
	}
	if info.Description != "Weekly sync" {
		t.Errorf("Description = %q, want %q", info.Description, "Weekly sync")
	}
	if !info.Announce {
		t.Errorf("Announce = false, want true")
	}
	if info.Locked {
		t.Errorf("Locked = true, want false")
	}
	if !info.JoinApproval {
		t.Errorf("JoinApproval = false, want true")
	}
	if info.EphemeralSeconds != 86400 {
		t.Errorf("EphemeralSeconds = %d, want 86400", info.EphemeralSeconds)
	}
	if len(info.Participants) != 2 {
		t.Fatalf("Participants = %d, want 2", len(info.Participants))
	}

	first := info.Participants[0]
	if first.PhoneNumber != "491700000001" || first.Role != "admin" || !first.IsSelf {
		t.Errorf("first participant = %+v, want phone 491700000001, admin, self", first)
	}
	second := info.Participants[1]
	if second.PhoneNumber != "" {
		t.Errorf("second participant phone = %q, want empty when unknown", second.PhoneNumber)
	}
	if second.IsSelf {
		t.Errorf("second participant IsSelf = true, want false")
	}

	call := bridge.lastCall(t)
	if got, want := call.Method, http.MethodGet; got != want {
		t.Errorf("method = %q, want %q", got, want)
	}
	if got, want := call.Path, "/api/groups/"+testGroupJID; got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
	if got, want := call.Header.Get("Authorization"), "Bearer "+bridge.token; got != want {
		t.Errorf("authorization = %q, want %q", got, want)
	}
}

func TestGetGroupRejectsEmptyAnswer(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodGet, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	bridge.start(t)

	if _, err := GetGroup(testGroupJID); err == nil {
		t.Fatalf("GetGroup returned no error for an empty group")
	}
}

func TestGetGroupHandlerReportsUnknownGroup(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodGet, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"success": false,
			"message": "group not found",
		})
	})
	bridge.start(t)

	result, _, err := getGroupHandler(context.Background(), nil, getGroupInput{JID: testGroupJID})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true for an unknown group")
	}

	text := toolText(t, result)
	for _, want := range []string{testGroupJID, "unknown group", "404", "group not found"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q does not contain %q", text, want)
		}
	}
}

func TestGetGroupHandlerReportsWhatsAppFailure(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodGet, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"success": false,
			"message": "lookup failed",
		})
	})
	bridge.start(t)

	result, _, err := getGroupHandler(context.Background(), nil, getGroupInput{JID: testGroupJID})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true")
	}

	text := toolText(t, result)
	for _, want := range []string{"WhatsApp", "502", "lookup failed"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q does not contain %q", text, want)
		}
	}
}

func TestGetGroupHandlerAnswersInReadOnlyMode(t *testing.T) {
	t.Setenv("READ_ONLY", "true")

	bridge := newFakeBridge(t)
	bridge.route(http.MethodGet, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, groupDetailBody())
	})
	bridge.start(t)

	result, _, err := getGroupHandler(context.Background(), nil, getGroupInput{JID: testGroupJID})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if result.IsError {
		t.Fatalf("read-only mode made get_group fail: %s", toolText(t, result))
	}
	if !strings.Contains(toolText(t, result), "Weekly sync") {
		t.Errorf("result does not contain the description")
	}
}

func TestGetGroupHandlerRequiresJID(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.start(t)

	result, _, err := getGroupHandler(context.Background(), nil, getGroupInput{JID: "   "})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true for a blank JID")
	}
	if bridge.callCount() != 0 {
		t.Errorf("bridge calls = %d, want 0", bridge.callCount())
	}
}

func TestCreateGroupSendsNameAndParticipants(t *testing.T) {
	const createdJID = "120363098765432101@g.us"

	bridge := newFakeBridge(t)
	bridge.route(http.MethodPost, "/api/groups", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "Group created",
			"jid":     createdJID,
		})
	})
	bridge.start(t)

	created, err := CreateGroup("Team", []string{"491700000001", "491700000002"})
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if created.JID != createdJID {
		t.Errorf("JID = %q, want %q", created.JID, createdJID)
	}
	if created.Message != "Group created" {
		t.Errorf("Message = %q, want %q", created.Message, "Group created")
	}

	var payload struct {
		Name         string   `json:"name"`
		Participants []string `json:"participants"`
	}
	call := bridge.lastCall(t)
	if err := json.Unmarshal(call.Body, &payload); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if payload.Name != "Team" {
		t.Errorf("name = %q, want %q", payload.Name, "Team")
	}
	if len(payload.Participants) != 2 || payload.Participants[0] != "491700000001" {
		t.Errorf("participants = %v, want both numbers", payload.Participants)
	}
}

func TestCreateGroupHandlerRejectsEmptyParticipants(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.start(t)

	result, out, err := createGroupHandler(context.Background(), nil, createGroupInput{
		Name:         "Team",
		Participants: []string{},
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true for an empty participant list")
	}
	if bridge.callCount() != 0 {
		t.Errorf("bridge calls = %d, want 0", bridge.callCount())
	}
	if success, _ := out["success"].(bool); success {
		t.Errorf("result claims success")
	}
	if !strings.Contains(toolText(t, result), "participants") {
		t.Errorf("text does not name the participants")
	}
}

func TestCreateGroupHandlerRejectsBlankParticipant(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.start(t)

	result, _, err := createGroupHandler(context.Background(), nil, createGroupInput{
		Name:         "Team",
		Participants: []string{"491700000001", "  "},
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true for a blank participant")
	}
	if got := toolText(t, result); !strings.Contains(got, "participant 2") {
		t.Errorf("text %q does not name participant 2", got)
	}
	if bridge.callCount() != 0 {
		t.Errorf("bridge calls = %d, want 0", bridge.callCount())
	}
}

func TestCreateGroupHandlerRejectsEmptyName(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.start(t)

	result, _, err := createGroupHandler(context.Background(), nil, createGroupInput{
		Name:         "   ",
		Participants: []string{"491700000001"},
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true for an empty name")
	}
	if bridge.callCount() != 0 {
		t.Errorf("bridge calls = %d, want 0", bridge.callCount())
	}
}

func TestCreateGroupHandlerReportsUnknownParticipant(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodPost, "/api/groups", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success": false,
			"message": "participant 491700000099 is not on WhatsApp",
		})
	})
	bridge.start(t)

	result, _, err := createGroupHandler(context.Background(), nil, createGroupInput{
		Name:         "Team",
		Participants: []string{"491700000099"},
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true")
	}
	text := toolText(t, result)
	for _, want := range []string{"491700000099", "400"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q does not contain %q", text, want)
		}
	}
}

func TestCreateGroupDoesNotTrustSuccessFalse(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodPost, "/api/groups", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"message": "creation refused",
		})
	})
	bridge.start(t)

	if _, err := CreateGroup("Team", []string{"491700000001"}); err == nil {
		t.Fatalf("CreateGroup returned no error for success false")
	}
}

func TestUpdateGroupHandlerSendsOnlyTheGivenField(t *testing.T) {
	description := "Weekly sync"

	bridge := newFakeBridge(t)
	bridge.route(http.MethodPut, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "Group updated",
			"applied": []string{"description"},
			"failed":  []any{},
		})
	})
	bridge.start(t)

	result, out, err := updateGroupHandler(context.Background(), nil, updateGroupInput{
		JID:         testGroupJID,
		Description: &description,
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if result.IsError {
		t.Fatalf("handler failed: %s", toolText(t, result))
	}
	if success, _ := out["success"].(bool); !success {
		t.Errorf("result does not claim success")
	}
	applied, _ := out["applied"].([]string)
	if len(applied) != 1 || applied[0] != "description" {
		t.Errorf("applied = %v, want [description]", applied)
	}

	var payload map[string]any
	call := bridge.lastCall(t)
	if err := json.Unmarshal(call.Body, &payload); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if len(payload) != 1 {
		t.Fatalf("payload keys = %v, want only description", payload)
	}
	if payload["description"] != description {
		t.Errorf("description = %v, want %q", payload["description"], description)
	}
}

func TestUpdateGroupHandlerReportsPartialFailure(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodPut, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"message": "partly applied",
			"applied": []string{"name"},
			"failed": []map[string]any{
				{"field": "description", "reason": "topic changed by another admin"},
			},
		})
	})
	bridge.start(t)

	name := "Renamed"
	description := "Weekly sync"

	result, out, err := updateGroupHandler(context.Background(), nil, updateGroupInput{
		JID:         testGroupJID,
		Name:        &name,
		Description: &description,
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true for a partial update")
	}

	text := toolText(t, result)
	for _, want := range []string{"applied: name", "description (topic changed by another admin)", "partly updated"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q does not contain %q", text, want)
		}
	}
	if success, _ := out["success"].(bool); success {
		t.Errorf("result claims success for a partial update")
	}

	failures, ok := out["failed"].([]GroupFieldFailure)
	if !ok || len(failures) != 1 || failures[0].Field != "description" || failures[0].Reason != "topic changed by another admin" {
		t.Errorf("structured failed = %#v, want one description failure", out["failed"])
	}
}

func TestUpdateGroupHandlerReportsRefusals(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     map[string]any
		retry    string
		contains []string
	}{
		{
			name:     "not allowed",
			status:   http.StatusForbidden,
			body:     map[string]any{"success": false, "message": "account is not an administrator"},
			contains: []string{"not allowed", "403", "administrator"},
		},
		{
			name:     "unknown group",
			status:   http.StatusNotFound,
			body:     map[string]any{"success": false, "message": "group not found"},
			contains: []string{testGroupJID, "unknown group", "404"},
		},
		{
			name:     "paced",
			status:   http.StatusTooManyRequests,
			body:     map[string]any{"success": false, "message": "slow down"},
			retry:    "3",
			contains: []string{"429", "3 seconds"},
		},
		{
			name:     "whatsapp failure",
			status:   http.StatusBadGateway,
			body:     map[string]any{"success": false, "message": "server error"},
			contains: []string{"502", "WhatsApp"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newFakeBridge(t)
			bridge.route(http.MethodPut, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
				if tc.retry != "" {
					w.Header().Set("Retry-After", tc.retry)
				}
				writeJSON(w, tc.status, tc.body)
			})
			bridge.start(t)

			announce := true
			result, out, err := updateGroupHandler(context.Background(), nil, updateGroupInput{
				JID:      testGroupJID,
				Announce: &announce,
			})
			if err != nil {
				t.Fatalf("handler error: %v", err)
			}
			if !result.IsError {
				t.Fatalf("IsError = false, want true")
			}
			text := toolText(t, result)
			for _, want := range tc.contains {
				if !strings.Contains(text, want) {
					t.Errorf("text %q does not contain %q", text, want)
				}
			}
			if success, _ := out["success"].(bool); success {
				t.Errorf("result claims success")
			}
		})
	}
}

func TestUpdateGroupHandlerKeepsOutcomesOfARefusal(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodPut, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"success": false,
			"message": "WhatsApp closed the connection",
			"applied": []string{"name"},
			"failed": []map[string]any{
				{"field": "locked", "reason": "not an administrator"},
			},
		})
	})
	bridge.start(t)

	name := "Renamed"
	locked := true

	result, _, err := updateGroupHandler(context.Background(), nil, updateGroupInput{
		JID:    testGroupJID,
		Name:   &name,
		Locked: &locked,
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true")
	}

	text := toolText(t, result)
	for _, want := range []string{"WhatsApp", "applied: name", "locked (not an administrator)"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q does not contain %q", text, want)
		}
	}
}

func TestUpdateGroupHandlerRejectsInputWithoutCallingTheBridge(t *testing.T) {
	oneHour := "1h"
	emptyName := ""

	cases := []struct {
		name     string
		input    updateGroupInput
		contains string
	}{
		{
			name:     "no field",
			input:    updateGroupInput{JID: testGroupJID},
			contains: "at least one",
		},
		{
			name:     "blank jid",
			input:    updateGroupInput{JID: " ", Announce: boolPtr(true)},
			contains: "jid is required",
		},
		{
			name:     "empty name",
			input:    updateGroupInput{JID: testGroupJID, Name: &emptyName},
			contains: "name must not be empty",
		},
		{
			name:     "invalid ephemeral",
			input:    updateGroupInput{JID: testGroupJID, Ephemeral: &oneHour},
			contains: "ephemeral must be one of",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := newFakeBridge(t)
			bridge.start(t)

			result, _, err := updateGroupHandler(context.Background(), nil, tc.input)
			if err != nil {
				t.Fatalf("handler error: %v", err)
			}
			if !result.IsError {
				t.Fatalf("IsError = false, want true")
			}
			if text := toolText(t, result); !strings.Contains(text, tc.contains) {
				t.Errorf("text %q does not contain %q", text, tc.contains)
			}
			if bridge.callCount() != 0 {
				t.Errorf("bridge calls = %d, want 0", bridge.callCount())
			}
		})
	}
}

func TestUpdateGroupHandlerDoesNotClaimAnEmptyOutcome(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodPut, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	bridge.start(t)

	announce := true
	result, _, err := updateGroupHandler(context.Background(), nil, updateGroupInput{
		JID:      testGroupJID,
		Announce: &announce,
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true when no field outcome was reported")
	}
}

func TestUpdateGroupHandlerDoesNotClaimSuccessFalse(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodPut, "/api/groups/"+testGroupJID, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"message": "WhatsApp took the name but answered no status",
			"applied": []string{"name"},
			"failed":  []any{},
		})
	})
	bridge.start(t)

	name := "Renamed"
	result, out, err := updateGroupHandler(context.Background(), nil, updateGroupInput{
		JID:  testGroupJID,
		Name: &name,
	})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true for success false")
	}
	if success, _ := out["success"].(bool); success {
		t.Errorf("result claims success for success false")
	}
	applied, _ := out["applied"].([]string)
	if len(applied) != 1 || applied[0] != "name" {
		t.Errorf("applied = %v, want [name] so the caller sees what changed", applied)
	}
}

func TestSetProfileAboutReturnsAcceptedText(t *testing.T) {
	const about = "Available 9 to 17"

	bridge := newFakeBridge(t)
	bridge.route(http.MethodPut, "/api/profile/about", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "Profile updated",
			"about":   about,
		})
	})
	bridge.start(t)

	accepted, err := SetProfileAbout(about)
	if err != nil {
		t.Fatalf("SetProfileAbout: %v", err)
	}
	if accepted != about {
		t.Errorf("about = %q, want %q", accepted, about)
	}

	var payload map[string]string
	call := bridge.lastCall(t)
	if err := json.Unmarshal(call.Body, &payload); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if payload["about"] != about {
		t.Errorf("sent about = %q, want %q", payload["about"], about)
	}
}

func TestSetProfileAboutHandlerRejectsEmptyText(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.start(t)

	result, _, err := setProfileAboutHandler(context.Background(), nil, setProfileAboutInput{About: "   "})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true for an empty about text")
	}
	if bridge.callCount() != 0 {
		t.Errorf("bridge calls = %d, want 0", bridge.callCount())
	}
}

func TestSetProfileAboutHandlerReportsBridgeFailure(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodPut, "/api/profile/about", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"success": false,
			"message": "status set failed",
		})
	})
	bridge.start(t)

	result, _, err := setProfileAboutHandler(context.Background(), nil, setProfileAboutInput{About: "Available 9 to 17"})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !result.IsError {
		t.Fatalf("IsError = false, want true")
	}
	if text := toolText(t, result); !strings.Contains(text, "status set failed") {
		t.Errorf("text %q does not carry the bridge message", text)
	}
}

func TestSetProfileAboutDoesNotTrustAnEmptyAnswer(t *testing.T) {
	bridge := newFakeBridge(t)
	bridge.route(http.MethodPut, "/api/profile/about", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "Profile updated",
		})
	})
	bridge.start(t)

	if _, err := SetProfileAbout("Available 9 to 17"); err == nil {
		t.Fatalf("SetProfileAbout returned no error without a stored text")
	}
}

func TestGroupChangesPayloadStaysSparse(t *testing.T) {
	if !(GroupChanges{}).empty() {
		t.Errorf("empty GroupChanges reported as not empty")
	}

	name := "Team"
	announce := true
	ephemeral := "24h"
	changes := GroupChanges{Name: &name, Announce: &announce, Ephemeral: &ephemeral}
	if changes.empty() {
		t.Errorf("filled GroupChanges reported as empty")
	}

	payload := changes.payload()
	if len(payload) != 3 {
		t.Fatalf("payload = %v, want three fields", payload)
	}
	if payload["name"] != name || payload["announce"] != announce || payload["ephemeral"] != ephemeral {
		t.Errorf("payload = %v, want name, announce and ephemeral", payload)
	}
	if _, ok := payload["description"]; ok {
		t.Errorf("payload contains an unset description")
	}
}

func TestNormalizeParticipants(t *testing.T) {
	if _, err := normalizeParticipants(nil); err == nil {
		t.Errorf("nil participants accepted")
	}
	if _, err := normalizeParticipants([]string{}); err == nil {
		t.Errorf("empty participants accepted")
	}
	if _, err := normalizeParticipants([]string{"491700000001", ""}); err == nil {
		t.Errorf("blank participant accepted")
	}

	got, err := normalizeParticipants([]string{" 491700000001 ", "491700000002"})
	if err != nil {
		t.Fatalf("normalizeParticipants: %v", err)
	}
	if len(got) != 2 || got[0] != "491700000001" {
		t.Errorf("participants = %v, want trimmed numbers", got)
	}
}

func TestDescribeBridgeError(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		jid      string
		contains []string
	}{
		{
			name:     "forbidden",
			err:      &bridgeError{StatusCode: http.StatusForbidden, Message: "read-only"},
			contains: []string{"not allowed", "403", "read-only"},
		},
		{
			name:     "unauthorized",
			err:      &bridgeError{StatusCode: http.StatusUnauthorized},
			contains: []string{"credentials", "401"},
		},
		{
			name:     "not found with jid",
			err:      &bridgeError{StatusCode: http.StatusNotFound},
			jid:      testGroupJID,
			contains: []string{testGroupJID, "404", "unknown group"},
		},
		{
			name:     "not found without jid",
			err:      &bridgeError{StatusCode: http.StatusNotFound},
			contains: []string{"404", "not found"},
		},
		{
			name:     "paced with wait",
			err:      &bridgeError{StatusCode: http.StatusTooManyRequests, RetryAfter: 3 * time.Second},
			contains: []string{"429", "3 seconds"},
		},
		{
			name:     "paced without wait",
			err:      &bridgeError{StatusCode: http.StatusTooManyRequests},
			contains: []string{"429", "retry later"},
		},
		{
			name:     "bad gateway",
			err:      &bridgeError{StatusCode: http.StatusBadGateway, Message: "boom"},
			contains: []string{"502", "WhatsApp", "boom"},
		},
		{
			name:     "bad request",
			err:      &bridgeError{StatusCode: http.StatusBadRequest, Message: "name too long"},
			contains: []string{"400", "name too long"},
		},
		{
			name:     "unknown status",
			err:      &bridgeError{StatusCode: 500},
			contains: []string{"bridge answered 500"},
		},
		{
			name:     "other error",
			err:      errors.New("request failed"),
			contains: []string{"request failed"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := describeBridgeError(tc.err, tc.jid)
			for _, want := range tc.contains {
				if !strings.Contains(text, want) {
					t.Errorf("text %q does not contain %q", text, want)
				}
			}
		})
	}
}

func TestBridgeErrorMessageAndRetryAfter(t *testing.T) {
	if got := errorMessage([]byte(`{"success":false,"message":"nope"}`)); got != "nope" {
		t.Errorf("JSON message = %q, want %q", got, "nope")
	}
	if got := errorMessage([]byte("plain text\n")); got != "plain text" {
		t.Errorf("plain message = %q, want %q", got, "plain text")
	}
	if got := errorMessage([]byte(`{"success":false}`)); got != "" {
		t.Errorf("message without text = %q, want empty", got)
	}

	header := http.Header{}
	header.Set("Retry-After", "7")
	if got, want := retryAfter(header), 7*time.Second; got != want {
		t.Errorf("Retry-After 7 = %v, want %v", got, want)
	}
	header.Set("Retry-After", "soon")
	if got := retryAfter(header); got != 0 {
		t.Errorf("invalid Retry-After = %v, want 0", got)
	}
	if got := retryAfter(http.Header{}); got != 0 {
		t.Errorf("missing Retry-After = %v, want 0", got)
	}
}

func boolPtr(value bool) *bool {
	return &value
}
