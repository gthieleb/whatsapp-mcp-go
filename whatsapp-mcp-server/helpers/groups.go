package helpers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Groups and the profile text. The bridge owns the WhatsApp calls; this file
// only speaks its HTTP contract and turns refusals into tool errors.

// GroupParticipant is one member of a group as the bridge reports it.
type GroupParticipant struct {
	JID         string `json:"jid"`
	PhoneNumber string `json:"phone_number,omitempty"`
	Role        string `json:"role"`
	IsSelf      bool   `json:"is_self"`
}

// GroupInfo is the group state GET /groups/{jid} returns. EphemeralSeconds is
// the disappearing-message timer, zero when it is off; the bridge sends it as
// the number field ephemeral.
type GroupInfo struct {
	JID              string             `json:"jid"`
	Name             string             `json:"name"`
	Description      string             `json:"description"`
	Announce         bool               `json:"announce"`
	Locked           bool               `json:"locked"`
	JoinApproval     bool               `json:"join_approval"`
	EphemeralSeconds int                `json:"ephemeral"`
	Participants     []GroupParticipant `json:"participants"`
}

// GroupChanges names only the fields a caller wants to change; nil means the
// field is left as it is.
type GroupChanges struct {
	Name         *string
	Description  *string
	Announce     *bool
	Locked       *bool
	JoinApproval *bool
	// Ephemeral is one of off, 24h, 7d or 90d.
	Ephemeral *string
}

// empty reports whether no field was selected.
func (c GroupChanges) empty() bool {
	return c.Name == nil && c.Description == nil && c.Announce == nil &&
		c.Locked == nil && c.JoinApproval == nil && c.Ephemeral == nil
}

// payload builds the sparse request body, so only selected fields are sent.
func (c GroupChanges) payload() map[string]any {
	out := map[string]any{}
	if c.Name != nil {
		out["name"] = *c.Name
	}
	if c.Description != nil {
		out["description"] = *c.Description
	}
	if c.Announce != nil {
		out["announce"] = *c.Announce
	}
	if c.Locked != nil {
		out["locked"] = *c.Locked
	}
	if c.JoinApproval != nil {
		out["join_approval"] = *c.JoinApproval
	}
	if c.Ephemeral != nil {
		out["ephemeral"] = *c.Ephemeral
	}
	return out
}

// GroupFieldFailure names one field the bridge could not change and why.
type GroupFieldFailure struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// GroupUpdateResult is the per-field outcome of PUT /groups/{jid}.
type GroupUpdateResult struct {
	JID     string              `json:"jid"`
	Success bool                `json:"success"`
	Message string              `json:"message,omitempty"`
	Applied []string            `json:"applied"`
	Failed  []GroupFieldFailure `json:"failed"`
}

// GroupCreation is the answer of POST /groups.
type GroupCreation struct {
	JID     string
	Message string
}

// GetGroup reads one group through GET /groups/{jid}.
func GetGroup(jid string) (*GroupInfo, error) {
	resp, err := doBridgeRequest(http.MethodGet, "/groups/"+url.PathEscape(jid), nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.apiError()
	}

	var answer struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
		GroupInfo
	}
	if err := json.Unmarshal(resp.Body, &answer); err != nil {
		return nil, fmt.Errorf("invalid group response: %w", err)
	}
	if answer.Success != nil && !*answer.Success {
		return nil, fmt.Errorf("bridge returned no group: %s", messageOr(answer.Message, "unknown reason"))
	}

	info := answer.GroupInfo
	if info.JID == "" {
		info.JID = jid
	}
	if info.Name == "" && len(info.Participants) == 0 {
		return nil, errors.New("bridge returned an empty group")
	}
	return &info, nil
}

// CreateGroup creates a group from a name and participants given as JIDs or
// international phone numbers.
func CreateGroup(name string, participants []string) (*GroupCreation, error) {
	payload := map[string]any{
		"name":         name,
		"participants": participants,
	}
	resp, err := doBridgeRequest(http.MethodPost, "/groups", payload)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.apiError()
	}

	var answer struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
		JID     string `json:"jid"`
	}
	if err := json.Unmarshal(resp.Body, &answer); err != nil {
		return nil, fmt.Errorf("invalid group creation response: %w", err)
	}
	if answer.Success != nil && !*answer.Success {
		return nil, fmt.Errorf("bridge did not create the group: %s", messageOr(answer.Message, "unknown reason"))
	}
	if answer.JID == "" {
		return nil, errors.New("bridge reported success without a group JID")
	}

	return &GroupCreation{JID: answer.JID, Message: answer.Message}, nil
}

// UpdateGroup applies the selected fields through PUT /groups/{jid}. A result
// is returned together with an error when the bridge refused the request but
// still reported per-field outcomes, so the caller can name both lists.
func UpdateGroup(jid string, changes GroupChanges) (*GroupUpdateResult, error) {
	resp, err := doBridgeRequest(http.MethodPut, "/groups/"+url.PathEscape(jid), changes.payload())
	if err != nil {
		return nil, err
	}

	result := &GroupUpdateResult{}
	decodeErr := json.Unmarshal(resp.Body, result)
	result.JID = jid

	if resp.StatusCode != http.StatusOK {
		refusal := resp.apiError()
		if decodeErr != nil || (len(result.Applied) == 0 && len(result.Failed) == 0) {
			return nil, refusal
		}
		return result, refusal
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("invalid group update response: %w", decodeErr)
	}

	return result, nil
}

// SetProfileAbout sets the profile about text and returns the text the bridge
// reports as accepted.
func SetProfileAbout(about string) (string, error) {
	resp, err := doBridgeRequest(http.MethodPut, "/profile/about", map[string]any{"about": about})
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", resp.apiError()
	}

	var answer struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
		About   string `json:"about"`
	}
	if err := json.Unmarshal(resp.Body, &answer); err != nil {
		return "", fmt.Errorf("invalid profile response: %w", err)
	}
	if answer.Success != nil && !*answer.Success {
		return "", fmt.Errorf("bridge did not set the profile text: %s", messageOr(answer.Message, "unknown reason"))
	}
	if answer.About == "" {
		return "", errors.New("bridge reported success without the stored profile text")
	}

	return answer.About, nil
}

// describeBridgeError turns a bridge refusal into text a model can act on. A
// non-refusal error (token, transport) is passed through unchanged. jid names
// the group for a 404 and may be empty for calls without a group.
func describeBridgeError(err error, jid string) string {
	var refusal *bridgeError
	if !errors.As(err, &refusal) {
		return err.Error()
	}

	var cause string
	switch refusal.StatusCode {
	case http.StatusBadRequest:
		cause = "the bridge rejected the input (400)"
	case http.StatusUnauthorized:
		cause = "the bridge rejected the credentials (401)"
	case http.StatusForbidden:
		cause = "not allowed (403): the bridge is in read-only mode or the account is not allowed to make this change"
	case http.StatusNotFound:
		if jid != "" {
			cause = fmt.Sprintf("unknown group %s (404)", jid)
		} else {
			cause = "not found (404)"
		}
	case http.StatusTooManyRequests:
		if refusal.RetryAfter > 0 {
			cause = fmt.Sprintf("the bridge is pacing writes (429): retry after %d seconds", int(refusal.RetryAfter.Seconds()))
		} else {
			cause = "the bridge is pacing writes (429): retry later"
		}
	case http.StatusBadGateway:
		cause = "WhatsApp reported an error (502)"
	default:
		cause = fmt.Sprintf("the bridge answered %d", refusal.StatusCode)
	}

	if refusal.Message != "" {
		return cause + ": " + refusal.Message
	}
	return cause
}

// describeUpdateOutcome names the applied and the failed fields of a partial
// update without claiming success.
func describeUpdateOutcome(result *GroupUpdateResult) string {
	failed := "none"
	if len(result.Failed) > 0 {
		parts := make([]string, 0, len(result.Failed))
		for _, failure := range result.Failed {
			if failure.Reason == "" {
				parts = append(parts, failure.Field)
				continue
			}
			parts = append(parts, fmt.Sprintf("%s (%s)", failure.Field, failure.Reason))
		}
		failed = strings.Join(parts, "; ")
	}

	if len(result.Applied) == 0 {
		return fmt.Sprintf("group %s was not updated; failed: %s", result.JID, failed)
	}
	return fmt.Sprintf("group %s was only partly updated; applied: %s; failed: %s",
		result.JID, strings.Join(result.Applied, ", "), failed)
}

// validEphemeralDuration lists the timer values the bridge accepts.
var validEphemeralDuration = map[string]bool{
	"off": true,
	"24h": true,
	"7d":  true,
	"90d": true,
}

// normalizeParticipants trims every entry and rejects an empty list or a blank
// entry, so an unusable create call never reaches the bridge.
func normalizeParticipants(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("participants must contain at least one JID or international phone number")
	}

	out := make([]string, 0, len(raw))
	for index, participant := range raw {
		participant = strings.TrimSpace(participant)
		if participant == "" {
			return nil, fmt.Errorf("participant %d is empty", index+1)
		}
		out = append(out, participant)
	}
	return out, nil
}

// messageOr falls back to a default when the bridge sent no message.
func messageOr(message, fallback string) string {
	if message == "" {
		return fallback
	}
	return message
}

// failedResult builds a tool error that carries the text the model reads and
// the structured fields it may inspect. The extra fields never claim success.
func failedResult(message string, fields map[string]any) (*mcp.CallToolResult, map[string]any, error) {
	out := map[string]any{"success": false, "error": message}
	for key, value := range fields {
		out[key] = value
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: message}},
	}, out, nil
}

type getGroupInput struct {
	JID string `json:"jid" jsonschema:"description:Group JID such as 120363012345678901@g.us"`
}

type createGroupInput struct {
	Name         string   `json:"name" jsonschema:"description:Group name - WhatsApp allows up to 25 characters"`
	Participants []string `json:"participants" jsonschema:"description:Non-empty list of participant JIDs or international phone numbers"`
}

type updateGroupInput struct {
	JID          string  `json:"jid" jsonschema:"description:Group JID such as 120363012345678901@g.us"`
	Name         *string `json:"name,omitempty" jsonschema:"description:New group name - leave out to keep the current one"`
	Description  *string `json:"description,omitempty" jsonschema:"description:New group description - leave out to keep the current one"`
	Announce     *bool   `json:"announce,omitempty" jsonschema:"description:true allows only admins to send messages"`
	Locked       *bool   `json:"locked,omitempty" jsonschema:"description:true allows only admins to edit group info"`
	JoinApproval *bool   `json:"join_approval,omitempty" jsonschema:"description:true requires admin approval before somebody can join"`
	Ephemeral    *string `json:"ephemeral,omitempty" jsonschema:"description:Disappearing message timer,enum:off|24h|7d|90d"`
}

type setProfileAboutInput struct {
	About string `json:"about" jsonschema:"description:Profile text to set - must not be empty"`
}

// getGroupHandler always answers, read-only or not: reading changes nothing.
func getGroupHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in getGroupInput,
) (*mcp.CallToolResult, any, error) {
	jid := strings.TrimSpace(in.JID)
	if jid == "" {
		return ErrResult("jid is required"), nil, nil
	}

	info, err := GetGroup(jid)
	if err != nil {
		return ErrResult(describeBridgeError(err, jid)), nil, nil
	}

	return OkResult(info), nil, nil
}

func createGroupHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in createGroupInput,
) (*mcp.CallToolResult, map[string]any, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return failedResult("name must not be empty", nil)
	}

	participants, err := normalizeParticipants(in.Participants)
	if err != nil {
		return failedResult(err.Error(), nil)
	}

	created, err := CreateGroup(name, participants)
	if err != nil {
		return failedResult(describeBridgeError(err, ""), nil)
	}

	return &mcp.CallToolResult{}, map[string]any{
		"success": true,
		"jid":     created.JID,
		"message": messageOr(created.Message, "Group created"),
	}, nil
}

func updateGroupHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in updateGroupInput,
) (*mcp.CallToolResult, map[string]any, error) {
	jid := strings.TrimSpace(in.JID)
	if jid == "" {
		return failedResult("jid is required", nil)
	}

	changes := GroupChanges{
		Name:         in.Name,
		Description:  in.Description,
		Announce:     in.Announce,
		Locked:       in.Locked,
		JoinApproval: in.JoinApproval,
		Ephemeral:    in.Ephemeral,
	}
	if changes.empty() {
		return failedResult("at least one of name, description, announce, locked, join_approval or ephemeral is required", nil)
	}
	if changes.Name != nil && strings.TrimSpace(*changes.Name) == "" {
		return failedResult("name must not be empty", nil)
	}
	if changes.Ephemeral != nil && !validEphemeralDuration[*changes.Ephemeral] {
		return failedResult(fmt.Sprintf("ephemeral must be one of off, 24h, 7d, 90d, got %q", *changes.Ephemeral), nil)
	}

	result, err := UpdateGroup(jid, changes)
	if err != nil {
		fields := map[string]any{}
		if result != nil {
			fields["applied"] = result.Applied
			fields["failed"] = result.Failed
		}
		message := describeBridgeError(err, jid)
		if result != nil && (len(result.Applied) > 0 || len(result.Failed) > 0) {
			message += "\n" + describeUpdateOutcome(result)
		}
		return failedResult(message, fields)
	}

	if len(result.Failed) > 0 {
		return failedResult(describeUpdateOutcome(result), map[string]any{
			"jid":     jid,
			"applied": result.Applied,
			"failed":  result.Failed,
		})
	}
	if len(result.Applied) == 0 {
		return failedResult("the bridge reported neither applied nor failed fields", map[string]any{"jid": jid})
	}
	if !result.Success {
		return failedResult("the bridge did not report the update as successful", map[string]any{
			"jid":     jid,
			"applied": result.Applied,
		})
	}

	return &mcp.CallToolResult{}, map[string]any{
		"success": true,
		"jid":     jid,
		"applied": result.Applied,
		"message": messageOr(result.Message, "Group updated"),
	}, nil
}

func setProfileAboutHandler(
	ctx context.Context,
	req *mcp.CallToolRequest,
	in setProfileAboutInput,
) (*mcp.CallToolResult, map[string]any, error) {
	if strings.TrimSpace(in.About) == "" {
		return failedResult("about must not be empty", nil)
	}

	accepted, err := SetProfileAbout(in.About)
	if err != nil {
		return failedResult(describeBridgeError(err, ""), nil)
	}

	return &mcp.CallToolResult{}, map[string]any{
		"success": true,
		"about":   accepted,
		"message": "Profile text updated",
	}, nil
}
