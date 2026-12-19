package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const (
	// maxGroupNameLength is WhatsApp's limit for a group name; a longer name
	// is rejected by the server with 406, so the bridge refuses it up front.
	maxGroupNameLength = 25

	// defaultWriteBudgetPerMin is the shared write budget (WRITE_BUDGET_PER_MIN).
	defaultWriteBudgetPerMin = 10

	// writeBudgetBurst is how many writes may go out back to back before the
	// budget paces them.
	writeBudgetBurst = 2

	// groupCallTimeout bounds every WhatsApp call made by these handlers.
	groupCallTimeout = 30 * time.Second

	// tokenEpsilon absorbs floating-point error in the budget arithmetic.
	tokenEpsilon = 1e-9
)

// groupClient is the slice of the WhatsApp client the group and profile
// handlers use. *whatsmeow.Client satisfies it unchanged; tests supply a fake
// that records calls and returns scripted results.
type groupClient interface {
	CreateGroup(ctx context.Context, req whatsmeow.ReqCreateGroup) (*types.GroupInfo, error)
	GetGroupInfo(ctx context.Context, jid types.JID) (*types.GroupInfo, error)
	SetGroupName(ctx context.Context, jid types.JID, name string) error
	SetGroupTopic(ctx context.Context, jid types.JID, previousID, newID, topic string) error
	SetGroupAnnounce(ctx context.Context, jid types.JID, announce bool) error
	SetGroupLocked(ctx context.Context, jid types.JID, locked bool) error
	SetGroupJoinApprovalMode(ctx context.Context, jid types.JID, mode bool) error
	SetDisappearingTimer(ctx context.Context, chat types.JID, timer time.Duration, settingTS time.Time) error
	SetStatusMessage(ctx context.Context, status types.SetStatusInput) error
}

// The real client is passed straight to the handlers; this line keeps the
// interface and the library in sync at compile time.
var _ groupClient = (*whatsmeow.Client)(nil)

// groupsAPI serves the group and profile endpoints. One instance is registered
// on the API mux; it shares one write budget across every write route.
type groupsAPI struct {
	client     groupClient
	self       types.JID
	budget     *writeBudget
	isReadOnly func() bool
	timeout    time.Duration
}

// newGroupsAPI wires the handlers to a client, the account's own JID (used for
// the participant "self" marker) and the shared write budget.
func newGroupsAPI(client groupClient, self types.JID, budget *writeBudget) *groupsAPI {
	return &groupsAPI{
		client:     client,
		self:       self,
		budget:     budget,
		isReadOnly: readOnly,
		timeout:    groupCallTimeout,
	}
}

// register mounts the new routes on the API mux.
func (a *groupsAPI) register(mux *http.ServeMux) {
	mux.HandleFunc("/groups", a.handleGroups)
	mux.HandleFunc("/groups/", a.handleGroup)
	mux.HandleFunc("/profile/about", a.handleProfileAbout)
}

// ownJID returns the linked account's own JID, or an empty JID while the client
// is still unpaired.
func ownJID(client *whatsmeow.Client) types.JID {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return types.EmptyJID
	}
	return *client.Store.ID
}

// --- group read ---------------------------------------------------------

// groupParticipant is one member in a group read response.
type groupParticipant struct {
	JID         string `json:"jid"`
	PhoneNumber string `json:"phone_number,omitempty"`
	Role        string `json:"role"`
	IsSelf      bool   `json:"is_self"`
}

// groupInfoResponse is the body of GET /api/groups/{jid}.
type groupInfoResponse struct {
	Success      bool               `json:"success"`
	Message      string             `json:"message"`
	JID          string             `json:"jid"`
	Name         string             `json:"name"`
	Description  string             `json:"description"`
	Announce     bool               `json:"announce"`
	Locked       bool               `json:"locked"`
	JoinApproval bool               `json:"join_approval"`
	Ephemeral    uint32             `json:"ephemeral"`
	Participants []groupParticipant `json:"participants"`
}

// handleGroup dispatches GET and PUT for /groups/{jid}.
func (a *groupsAPI) handleGroup(w http.ResponseWriter, r *http.Request) {
	raw := strings.Trim(strings.TrimPrefix(r.URL.Path, "/groups/"), "/")
	if raw == "" {
		respondAPIError(w, http.StatusBadRequest, "Missing group JID")
		return
	}
	jid, err := types.ParseJID(raw)
	if err != nil || jid.Server != types.GroupServer || jid.User == "" {
		respondAPIError(w, http.StatusBadRequest, fmt.Sprintf("%q is not a group JID", raw))
		return
	}

	switch r.Method {
	case http.MethodGet:
		a.readGroup(w, r, jid)
	case http.MethodPut:
		a.updateGroup(w, r, jid)
	default:
		respondAPIError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// readGroup answers GET /api/groups/{jid}. Reads are never gated by READ_ONLY
// and never paced.
func (a *groupsAPI) readGroup(w http.ResponseWriter, r *http.Request, jid types.JID) {
	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()

	info, err := a.client.GetGroupInfo(ctx, jid)
	if err != nil {
		a.respondGroupError(w, jid, err)
		return
	}
	if info == nil {
		respondAPIError(w, http.StatusBadGateway, fmt.Sprintf("WhatsApp returned no data for group %s", jid))
		return
	}

	respondJSON(w, http.StatusOK, groupInfoResponse{
		Success:      true,
		Message:      "Group info",
		JID:          jid.String(),
		Name:         info.Name,
		Description:  info.Topic,
		Announce:     info.IsAnnounce,
		Locked:       info.IsLocked,
		JoinApproval: info.IsJoinApprovalRequired,
		Ephemeral:    info.DisappearingTimer,
		Participants: a.participants(info.Participants),
	})
}

// participants renders the library's participant list with role and self marker.
func (a *groupsAPI) participants(list []types.GroupParticipant) []groupParticipant {
	out := make([]groupParticipant, 0, len(list))
	for _, p := range list {
		out = append(out, groupParticipant{
			JID:         p.JID.String(),
			PhoneNumber: participantPhone(p),
			Role:        participantRole(p),
			IsSelf:      a.isSelfParticipant(p),
		})
	}
	return out
}

// participantPhone returns the participant's phone number when known: the
// explicit phone-number JID if WhatsApp sent one, otherwise the user part of a
// phone-number JID.
func participantPhone(p types.GroupParticipant) string {
	if !p.PhoneNumber.IsEmpty() {
		return p.PhoneNumber.User
	}
	if p.JID.Server == types.DefaultUserServer {
		return p.JID.User
	}
	return ""
}

// participantRole names the participant's role in the group.
func participantRole(p types.GroupParticipant) string {
	switch {
	case p.IsSuperAdmin:
		return "superadmin"
	case p.IsAdmin:
		return "admin"
	default:
		return "member"
	}
}

// isSelfParticipant reports whether the participant is the linked account. The
// account may be stored as a phone-number JID or as a LID, so every JID the
// participant carries is compared by server and user.
func (a *groupsAPI) isSelfParticipant(p types.GroupParticipant) bool {
	if a.self.IsEmpty() {
		return false
	}
	for _, candidate := range []types.JID{p.JID, p.PhoneNumber, p.LID} {
		if candidate.IsEmpty() {
			continue
		}
		if candidate.Server == a.self.Server && candidate.User == a.self.User {
			return true
		}
	}
	return false
}

// --- group creation -----------------------------------------------------

type createGroupRequest struct {
	Name         string   `json:"name"`
	Participants []string `json:"participants"`
}

// failedParticipant names one participant WhatsApp refused to add.
type failedParticipant struct {
	JID   string `json:"jid"`
	Error int    `json:"error"`
}

// createGroupResponse is the body of POST /api/groups.
type createGroupResponse struct {
	Success            bool                `json:"success"`
	Message            string              `json:"message"`
	JID                string              `json:"jid,omitempty"`
	FailedParticipants []failedParticipant `json:"failed_participants,omitempty"`
}

// handleGroups answers POST /api/groups.
func (a *groupsAPI) handleGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respondAPIError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if !a.requireWrite(w, r) {
		return
	}

	var req createGroupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAPIError(w, http.StatusBadRequest, fmt.Sprintf("Invalid request body: %v", err))
		return
	}

	createReq, err := buildGroupCreateRequest(req)
	if err != nil {
		respondAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.requireBudget(w, r) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()

	info, err := a.client.CreateGroup(ctx, createReq)
	if err != nil {
		status, msg := mapWhatsAppError(err)
		respondAPIError(w, status, msg)
		return
	}
	if info == nil {
		respondAPIError(w, http.StatusBadGateway, "WhatsApp returned no data for the new group")
		return
	}

	if failed := refusedParticipants(info.Participants); len(failed) > 0 {
		slog.Warn("group created with refused participants",
			"group_jid", info.JID.String(), "failed", len(failed))
		respondJSON(w, http.StatusBadGateway, createGroupResponse{
			Success: false,
			Message: fmt.Sprintf("WhatsApp refused participant %s; the group %s was created without them",
				failed[0].JID, info.JID.String()),
			JID:                info.JID.String(),
			FailedParticipants: failed,
		})
		return
	}

	slog.Info("group created", "group_jid", info.JID.String(), "participants", len(createReq.Participants))
	respondJSON(w, http.StatusOK, createGroupResponse{
		Success: true,
		Message: "Group created",
		JID:     info.JID.String(),
	})
}

// buildGroupCreateRequest validates the input and resolves every participant
// before WhatsApp is contacted.
func buildGroupCreateRequest(req createGroupRequest) (whatsmeow.ReqCreateGroup, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return whatsmeow.ReqCreateGroup{}, errors.New("name is required")
	}
	if utf8.RuneCountInString(name) > maxGroupNameLength {
		return whatsmeow.ReqCreateGroup{}, fmt.Errorf("name must be at most %d characters", maxGroupNameLength)
	}
	if len(req.Participants) == 0 {
		return whatsmeow.ReqCreateGroup{}, errors.New("at least one participant is required")
	}

	participants := make([]types.JID, 0, len(req.Participants))
	for _, raw := range req.Participants {
		jid, err := resolveParticipantJID(raw)
		if err != nil {
			return whatsmeow.ReqCreateGroup{}, fmt.Errorf("participant %q is not a phone number or user JID: %v", raw, err)
		}
		participants = append(participants, jid)
	}

	return whatsmeow.ReqCreateGroup{
		Name:         name,
		Participants: participants,
	}, nil
}

// resolveParticipantJID turns a participant given as an international phone
// number or as a JID into a JID. It mirrors the recipient handling of /send: a
// value without "@" is a phone number on the user server.
func resolveParticipantJID(raw string) (types.JID, error) {
	value := strings.TrimSpace(raw)
	value = strings.TrimPrefix(value, "+")
	if value == "" {
		return types.EmptyJID, errors.New("empty value")
	}

	if strings.Contains(value, "@") {
		jid, err := types.ParseJID(value)
		if err != nil {
			return types.EmptyJID, err
		}
		if jid.User == "" {
			return types.EmptyJID, errors.New("missing user part")
		}
		if jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer {
			return types.EmptyJID, errors.New("not a user JID")
		}
		return jid, nil
	}

	for _, r := range value {
		if r < '0' || r > '9' {
			return types.EmptyJID, errors.New("phone number must contain digits only")
		}
	}
	return types.NewJID(value, types.DefaultUserServer), nil
}

// refusedParticipants lists the participants WhatsApp answered with an error
// code while creating the group.
func refusedParticipants(list []types.GroupParticipant) []failedParticipant {
	failed := []failedParticipant{}
	for _, p := range list {
		if p.Error == 0 {
			continue
		}
		failed = append(failed, failedParticipant{JID: p.JID.String(), Error: p.Error})
	}
	return failed
}

// --- group update -------------------------------------------------------

// updateGroupRequest carries only the fields PUT /api/groups/{jid} accepts.
// Pointers keep "absent" apart from an explicit false or empty string.
type updateGroupRequest struct {
	Name         *string `json:"name"`
	Description  *string `json:"description"`
	Announce     *bool   `json:"announce"`
	Locked       *bool   `json:"locked"`
	JoinApproval *bool   `json:"join_approval"`
	Ephemeral    *string `json:"ephemeral"`
}

// groupUpdatePlan is a validated update: every present field is normalized.
type groupUpdatePlan struct {
	name         *string
	description  *string
	announce     *bool
	locked       *bool
	joinApproval *bool
	ephemeral    *time.Duration
}

// fieldCount reports how many fields the plan carries.
func (p groupUpdatePlan) fieldCount() int {
	n := 0
	for _, present := range []bool{
		p.name != nil,
		p.description != nil,
		p.announce != nil,
		p.locked != nil,
		p.joinApproval != nil,
		p.ephemeral != nil,
	} {
		if present {
			n++
		}
	}
	return n
}

// ephemeralValues maps the API's timer names to the library's durations.
var ephemeralValues = map[string]time.Duration{
	"off": whatsmeow.DisappearingTimerOff,
	"24h": whatsmeow.DisappearingTimer24Hours,
	"7d":  whatsmeow.DisappearingTimer7Days,
	"90d": whatsmeow.DisappearingTimer90Days,
}

// fieldOutcome reports the result for one requested field.
type fieldOutcome struct {
	Field  string `json:"field"`
	Reason string `json:"reason,omitempty"`
}

// updateGroupResponse is the body of PUT /api/groups/{jid}. Success is true
// only when every requested field was applied.
type updateGroupResponse struct {
	Success bool           `json:"success"`
	Message string         `json:"message"`
	Applied []string       `json:"applied"`
	Failed  []fieldOutcome `json:"failed"`
}

// updateGroup answers PUT /api/groups/{jid}.
func (a *groupsAPI) updateGroup(w http.ResponseWriter, r *http.Request, jid types.JID) {
	if !a.requireWrite(w, r) {
		return
	}

	plan, err := parseGroupUpdate(r.Body)
	if err != nil {
		respondAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.requireBudget(w, r) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()

	applied, failed, firstErr := a.applyGroupUpdate(ctx, jid, plan)

	resp := updateGroupResponse{
		Success: len(failed) == 0,
		Message: fmt.Sprintf("%d of %d fields applied", len(applied), plan.fieldCount()),
		Applied: applied,
		Failed:  failed,
	}

	if len(applied) == 0 {
		status, msg := mapWhatsAppError(firstErr)
		resp.Message = fmt.Sprintf("no fields applied: %s", msg)
		slog.Warn("group update failed", "group_jid", jid.String(), "err", firstErr)
		respondJSON(w, status, resp)
		return
	}

	if len(failed) > 0 {
		slog.Warn("group update partly failed",
			"group_jid", jid.String(), "applied", applied, "failed", len(failed))
	}
	respondJSON(w, http.StatusOK, resp)
}

// applyGroupUpdate sends the present fields one after another and records the
// outcome per field.
func (a *groupsAPI) applyGroupUpdate(ctx context.Context, jid types.JID, plan groupUpdatePlan) (applied []string, failed []fieldOutcome, firstErr error) {
	applied = []string{}
	failed = []fieldOutcome{}

	apply := func(field string, call func() error) {
		if err := call(); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			failed = append(failed, fieldOutcome{Field: field, Reason: err.Error()})
			return
		}
		applied = append(applied, field)
	}

	if plan.name != nil {
		apply("name", func() error { return a.client.SetGroupName(ctx, jid, *plan.name) })
	}
	if plan.description != nil {
		// Empty previous and new IDs let the library fetch the current topic ID
		// and generate a fresh one; the bridge stays out of WhatsApp's
		// optimistic-concurrency details.
		apply("description", func() error {
			return a.client.SetGroupTopic(ctx, jid, "", "", *plan.description)
		})
	}
	if plan.announce != nil {
		apply("announce", func() error { return a.client.SetGroupAnnounce(ctx, jid, *plan.announce) })
	}
	if plan.locked != nil {
		apply("locked", func() error { return a.client.SetGroupLocked(ctx, jid, *plan.locked) })
	}
	if plan.joinApproval != nil {
		apply("join_approval", func() error {
			return a.client.SetGroupJoinApprovalMode(ctx, jid, *plan.joinApproval)
		})
	}
	if plan.ephemeral != nil {
		// Group timers ignore the setting timestamp.
		apply("ephemeral", func() error {
			return a.client.SetDisappearingTimer(ctx, jid, *plan.ephemeral, time.Time{})
		})
	}

	return applied, failed, firstErr
}

// parseGroupUpdate decodes and validates an update body. Unknown fields, an
// invalid ephemeral value, an invalid name and an empty body are all refused
// here, before any WhatsApp call.
func parseGroupUpdate(body io.Reader) (groupUpdatePlan, error) {
	var req updateGroupRequest
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return groupUpdatePlan{}, fmt.Errorf("Invalid request body: %v", err)
	}

	var plan groupUpdatePlan

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return groupUpdatePlan{}, errors.New("name must not be empty")
		}
		if utf8.RuneCountInString(name) > maxGroupNameLength {
			return groupUpdatePlan{}, fmt.Errorf("name must be at most %d characters", maxGroupNameLength)
		}
		plan.name = &name
	}

	if req.Description != nil {
		description := *req.Description
		plan.description = &description
	}

	plan.announce = req.Announce
	plan.locked = req.Locked
	plan.joinApproval = req.JoinApproval

	if req.Ephemeral != nil {
		key := strings.ToLower(strings.TrimSpace(*req.Ephemeral))
		timer, ok := ephemeralValues[key]
		if !ok {
			return groupUpdatePlan{}, fmt.Errorf("ephemeral must be one of off, 24h, 7d, 90d (got %q)", *req.Ephemeral)
		}
		plan.ephemeral = &timer
	}

	if plan.fieldCount() == 0 {
		return groupUpdatePlan{}, errors.New("at least one of name, description, announce, locked, join_approval, ephemeral is required")
	}
	return plan, nil
}

// --- profile about ------------------------------------------------------

type profileAboutRequest struct {
	About string `json:"about"`
}

// profileAboutResponse is the body of PUT /api/profile/about.
type profileAboutResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	About   string `json:"about"`
}

// handleProfileAbout answers PUT /api/profile/about.
func (a *groupsAPI) handleProfileAbout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		respondAPIError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if !a.requireWrite(w, r) {
		return
	}

	var req profileAboutRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAPIError(w, http.StatusBadRequest, fmt.Sprintf("Invalid request body: %v", err))
		return
	}
	about := strings.TrimSpace(req.About)
	if about == "" {
		respondAPIError(w, http.StatusBadRequest, "about must not be empty")
		return
	}
	if !a.requireBudget(w, r) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()

	if err := a.client.SetStatusMessage(ctx, types.SetStatusInput{Text: &about}); err != nil {
		status, msg := mapWhatsAppError(err)
		respondAPIError(w, status, msg)
		return
	}

	slog.Info("profile about text set")
	respondJSON(w, http.StatusOK, profileAboutResponse{
		Success: true,
		Message: "Profile about text updated",
		About:   about,
	})
}

// --- shared helpers -----------------------------------------------------

// apiErrorBody is the error envelope of every new endpoint.
type apiErrorBody struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// respondAPIError writes the house error envelope: success false plus a
// human-readable message.
func respondAPIError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, apiErrorBody{Success: false, Message: message})
}

// requireWrite refuses a write when READ_ONLY is enabled and never lets the
// call reach WhatsApp in that case.
func (a *groupsAPI) requireWrite(w http.ResponseWriter, r *http.Request) bool {
	if a.isReadOnly() {
		slog.Warn("write blocked: READ_ONLY is enabled", "path", r.URL.Path)
		respondAPIError(w, http.StatusForbidden, "Writing is disabled (READ_ONLY=true)")
		return false
	}
	return true
}

// requireBudget takes one token from the shared write budget, answering 429
// with Retry-After when the budget is exhausted.
func (a *groupsAPI) requireBudget(w http.ResponseWriter, r *http.Request) bool {
	ok, retryAfter := a.budget.reserve()
	if ok {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	slog.Warn("write budget exhausted", "path", r.URL.Path, "retry_after_s", retryAfter)
	respondAPIError(w, http.StatusTooManyRequests,
		fmt.Sprintf("Write budget exhausted; retry after %d seconds", retryAfter))
	return false
}

// respondGroupError maps a library error onto the bridge's HTTP contract and
// names the group in the message.
func (a *groupsAPI) respondGroupError(w http.ResponseWriter, jid types.JID, err error) {
	status, msg := mapWhatsAppError(err)
	if status == http.StatusNotFound {
		msg = "Unknown group or the account is not a member"
	}
	slog.Warn("group call failed", "group_jid", jid.String(), "status", status, "err", err)
	respondAPIError(w, status, fmt.Sprintf("%s (group %s)", msg, jid))
}

// mapWhatsAppError translates a library error into the bridge's HTTP status:
// 404 for a group the account cannot see, 403 for a permission refusal, 429 for
// a rate limit WhatsApp reports, and 502 for anything else.
func mapWhatsAppError(err error) (int, string) {
	if err == nil {
		return http.StatusBadGateway, "WhatsApp request failed"
	}

	code := 0
	var iqErr *whatsmeow.IQError
	if errors.As(err, &iqErr) {
		code = iqErr.Code
	}

	switch {
	case errors.Is(err, whatsmeow.ErrGroupNotFound),
		errors.Is(err, whatsmeow.ErrNotInGroup),
		code == http.StatusNotFound:
		return http.StatusNotFound, "Unknown group"
	case errors.Is(err, whatsmeow.ErrIQNotAuthorized),
		errors.Is(err, whatsmeow.ErrIQForbidden),
		code == http.StatusUnauthorized,
		code == http.StatusForbidden:
		return http.StatusForbidden, "WhatsApp refused the request: the account lacks permission"
	case errors.Is(err, whatsmeow.ErrIQRateOverLimit),
		code == http.StatusTooManyRequests:
		return http.StatusTooManyRequests, "WhatsApp rate limit reached"
	default:
		return http.StatusBadGateway, fmt.Sprintf("WhatsApp request failed: %v", err)
	}
}

// --- write budget -------------------------------------------------------

// writeBudget is a token bucket shared by every write endpoint, so the pace is
// per account rather than per route. The clock is injectable for tests.
type writeBudget struct {
	mu     sync.Mutex
	perMin float64
	burst  float64
	tokens float64
	last   time.Time
	now    func() time.Time
}

// newWriteBudget builds a full bucket. A non-positive limit falls back to the
// default; a nil clock means time.Now.
func newWriteBudget(perMin int, now func() time.Time) *writeBudget {
	if perMin <= 0 {
		perMin = defaultWriteBudgetPerMin
	}
	if now == nil {
		now = time.Now
	}
	return &writeBudget{
		perMin: float64(perMin),
		burst:  writeBudgetBurst,
		tokens: writeBudgetBurst,
		last:   now(),
		now:    now,
	}
}

// newWriteBudgetFromEnv builds the budget from WRITE_BUDGET_PER_MIN.
func newWriteBudgetFromEnv(now func() time.Time) *writeBudget {
	return newWriteBudget(writeBudgetPerMin(), now)
}

// writeBudgetPerMin reads WRITE_BUDGET_PER_MIN, falling back to the default for
// an unset, non-numeric or non-positive value.
func writeBudgetPerMin() int {
	raw := strings.TrimSpace(os.Getenv("WRITE_BUDGET_PER_MIN"))
	if raw == "" {
		return defaultWriteBudgetPerMin
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		slog.Warn("invalid WRITE_BUDGET_PER_MIN, using default",
			"value", raw, "default", defaultWriteBudgetPerMin)
		return defaultWriteBudgetPerMin
	}
	return value
}

// reserve takes one token and reports whether the write may proceed. When it
// may not, retryAfter is the number of whole seconds until a token is back.
func (b *writeBudget) reserve() (ok bool, retryAfter int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.now()
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = math.Min(b.burst, b.tokens+elapsed*(b.perMin/60))
		b.last = now
	}

	// The refill arithmetic is floating point, so a token that is back exactly
	// at a whole second would otherwise be reported as missing.
	if b.tokens+tokenEpsilon >= 1 {
		b.tokens = math.Max(0, b.tokens-1)
		return true, 0
	}

	seconds := int(math.Ceil((1-b.tokens)/(b.perMin/60) - tokenEpsilon))
	if seconds < 1 {
		seconds = 1
	}
	return false, seconds
}
