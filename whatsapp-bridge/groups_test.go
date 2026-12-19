package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const testGroupJID = "120363021800000001@g.us"

// --- fake client --------------------------------------------------------

// fakeCall records one call the handlers made against the fake client.
type fakeCall struct {
	Method       string
	JID          types.JID
	Text         string
	PreviousID   string
	NewID        string
	Flag         bool
	Timer        time.Duration
	Participants []types.JID
}

// fakeGroupClient implements groupClient: it records every call and returns the
// scripted results, so a handler test can assert both the call and the answer
// without a WhatsApp connection.
type fakeGroupClient struct {
	groupInfo    *types.GroupInfo
	groupInfoErr error

	createInfo *types.GroupInfo
	createErr  error

	nameErr         error
	topicErr        error
	announceErr     error
	lockedErr       error
	joinApprovalErr error
	timerErr        error
	statusErr       error

	calls []fakeCall
}

func (f *fakeGroupClient) record(c fakeCall) { f.calls = append(f.calls, c) }

func (f *fakeGroupClient) methods() []string {
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.Method)
	}
	return out
}

func (f *fakeGroupClient) CreateGroup(_ context.Context, req whatsmeow.ReqCreateGroup) (*types.GroupInfo, error) {
	f.record(fakeCall{Method: "CreateGroup", Text: req.Name, Participants: req.Participants})
	if f.createErr != nil {
		return nil, f.createErr
	}
	return f.createInfo, nil
}

func (f *fakeGroupClient) GetGroupInfo(_ context.Context, jid types.JID) (*types.GroupInfo, error) {
	f.record(fakeCall{Method: "GetGroupInfo", JID: jid})
	if f.groupInfoErr != nil {
		return nil, f.groupInfoErr
	}
	return f.groupInfo, nil
}

func (f *fakeGroupClient) SetGroupName(_ context.Context, jid types.JID, name string) error {
	f.record(fakeCall{Method: "SetGroupName", JID: jid, Text: name})
	return f.nameErr
}

func (f *fakeGroupClient) SetGroupTopic(_ context.Context, jid types.JID, previousID, newID, topic string) error {
	f.record(fakeCall{Method: "SetGroupTopic", JID: jid, PreviousID: previousID, NewID: newID, Text: topic})
	return f.topicErr
}

func (f *fakeGroupClient) SetGroupAnnounce(_ context.Context, jid types.JID, announce bool) error {
	f.record(fakeCall{Method: "SetGroupAnnounce", JID: jid, Flag: announce})
	return f.announceErr
}

func (f *fakeGroupClient) SetGroupLocked(_ context.Context, jid types.JID, locked bool) error {
	f.record(fakeCall{Method: "SetGroupLocked", JID: jid, Flag: locked})
	return f.lockedErr
}

func (f *fakeGroupClient) SetGroupJoinApprovalMode(_ context.Context, jid types.JID, mode bool) error {
	f.record(fakeCall{Method: "SetGroupJoinApprovalMode", JID: jid, Flag: mode})
	return f.joinApprovalErr
}

func (f *fakeGroupClient) SetDisappearingTimer(_ context.Context, chat types.JID, timer time.Duration, _ time.Time) error {
	f.record(fakeCall{Method: "SetDisappearingTimer", JID: chat, Timer: timer})
	return f.timerErr
}

func (f *fakeGroupClient) SetStatusMessage(_ context.Context, status types.SetStatusInput) error {
	text := ""
	if status.Text != nil {
		text = *status.Text
	}
	f.record(fakeCall{Method: "SetStatusMessage", Text: text})
	return f.statusErr
}

// --- test harness -------------------------------------------------------

// fakeClock is the injected clock of the write budget.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }
func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
}
func testSelfJID() types.JID { return types.NewJID("491700000001", types.DefaultUserServer) }
func groupJID(t *testing.T) types.JID {
	t.Helper()
	return types.NewJID("120363021800000001", types.GroupServer)
}

// newGroupsTestMux wires the handlers to a fake client without touching the
// environment; callers decide whether they test writes (READ_ONLY=false).
func newGroupsTestMux(fake *fakeGroupClient, clock *fakeClock) *http.ServeMux {
	api := newGroupsAPI(fake, testSelfJID(), newWriteBudget(defaultWriteBudgetPerMin, clock.Now))
	mux := http.NewServeMux()
	api.register(mux)
	return mux
}

// newWritableGroupsTestMux enables writes and returns the fake-backed mux.
func newWritableGroupsTestMux(t *testing.T, fake *fakeGroupClient, clock *fakeClock) *http.ServeMux {
	t.Helper()
	t.Setenv("READ_ONLY", "false")
	return newGroupsTestMux(fake, clock)
}

func doGroupsRequest(mux *http.ServeMux, method, target, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rec
}

// testGroupInfo is a complete group fixture: name, topic, every setting and
// three participants (self, admin, member with a LID only).
func testGroupInfo() *types.GroupInfo {
	self := testSelfJID()
	admin := types.NewJID("491700000002", types.DefaultUserServer)
	hidden := types.NewJID("5550001", types.HiddenUserServer)

	info := &types.GroupInfo{}
	info.JID = groupJIDNoTest()
	info.Name = "Familie"
	info.Topic = "Weekly sync"
	info.IsAnnounce = true
	info.IsLocked = true
	info.IsJoinApprovalRequired = true
	info.IsEphemeral = true
	info.DisappearingTimer = 86400
	info.Participants = []types.GroupParticipant{
		{JID: self, PhoneNumber: self, IsSuperAdmin: true},
		{JID: admin, PhoneNumber: admin, IsAdmin: true},
		{JID: hidden, LID: hidden, DisplayName: "~4711"},
	}
	return info
}

func groupJIDNoTest() types.JID { return types.NewJID("120363021800000001", types.GroupServer) }

func requireAPIError(t *testing.T, rec *httptest.ResponseRecorder, status int, messageContains string) {
	t.Helper()
	require.Equal(t, status, rec.Code)
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var body struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), "body: %s", rec.Body.String())
	require.False(t, body.Success)
	require.Contains(t, body.Message, messageContains)
}

func requireNoCalls(t *testing.T, fake *fakeGroupClient) {
	t.Helper()
	require.Empty(t, fake.methods(), "no WhatsApp call may happen")
}

// --- group read ---------------------------------------------------------

// TestGroupsReadReturnsEveryField covers the read endpoint and the test seam:
// the HTTP answer carries every specified field and the fake recorded exactly
// the one library call the handler needed.
func TestGroupsReadReturnsEveryField(t *testing.T) {
	fake := &fakeGroupClient{groupInfo: testGroupInfo()}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodGet, "/groups/"+testGroupJID, "")
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Success      bool   `json:"success"`
		Message      string `json:"message"`
		JID          string `json:"jid"`
		Name         string `json:"name"`
		Description  string `json:"description"`
		Announce     bool   `json:"announce"`
		Locked       bool   `json:"locked"`
		JoinApproval bool   `json:"join_approval"`
		Ephemeral    uint32 `json:"ephemeral"`
		Participants []struct {
			JID         string `json:"jid"`
			PhoneNumber string `json:"phone_number"`
			Role        string `json:"role"`
			IsSelf      bool   `json:"is_self"`
		} `json:"participants"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	require.True(t, body.Success)
	require.Equal(t, testGroupJID, body.JID)
	require.Equal(t, "Familie", body.Name)
	require.Equal(t, "Weekly sync", body.Description)
	require.True(t, body.Announce)
	require.True(t, body.Locked)
	require.True(t, body.JoinApproval)
	require.Equal(t, uint32(86400), body.Ephemeral)

	require.Len(t, body.Participants, 3)
	require.Equal(t, testSelfJID().String(), body.Participants[0].JID)
	require.Equal(t, "491700000001", body.Participants[0].PhoneNumber)
	require.Equal(t, "superadmin", body.Participants[0].Role)
	require.True(t, body.Participants[0].IsSelf)

	require.Equal(t, "admin", body.Participants[1].Role)
	require.False(t, body.Participants[1].IsSelf)

	// A LID-only participant has no known phone number.
	require.Equal(t, "member", body.Participants[2].Role)
	require.Empty(t, body.Participants[2].PhoneNumber)
	require.False(t, body.Participants[2].IsSelf)

	require.Equal(t, []string{"GetGroupInfo"}, fake.methods())
	require.Equal(t, groupJIDNoTest(), fake.calls[0].JID)
}

// TestGroupsReadUnknownGroupIs404 maps a group the account cannot see to 404
// with a JSON error naming the JID.
func TestGroupsReadUnknownGroupIs404(t *testing.T) {
	fake := &fakeGroupClient{groupInfoErr: whatsmeow.ErrGroupNotFound}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodGet, "/groups/"+testGroupJID, "")
	requireAPIError(t, rec, http.StatusNotFound, testGroupJID)
}

// TestGroupsReadWhatsAppFailureIs502 maps any other library failure to 502 and
// never answers an empty group.
func TestGroupsReadWhatsAppFailureIs502(t *testing.T) {
	fake := &fakeGroupClient{groupInfoErr: errors.New("socket closed")}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodGet, "/groups/"+testGroupJID, "")
	requireAPIError(t, rec, http.StatusBadGateway, "socket closed")
}

// TestGroupsReadEmptyResultIs502 guards the case where the library returns no
// info and no error: an empty group must not be reported as found.
func TestGroupsReadEmptyResultIs502(t *testing.T) {
	fake := &fakeGroupClient{}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodGet, "/groups/"+testGroupJID, "")
	requireAPIError(t, rec, http.StatusBadGateway, testGroupJID)
}

// TestGroupsReadRejectsNonGroupJID refuses a JID that is not a group.
func TestGroupsReadRejectsNonGroupJID(t *testing.T) {
	fake := &fakeGroupClient{groupInfo: testGroupInfo()}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	for _, path := range []string{"/groups/491700000002@s.whatsapp.net", "/groups/"} {
		rec := doGroupsRequest(mux, http.MethodGet, path, "")
		require.Equal(t, http.StatusBadRequest, rec.Code, "path %s", path)
	}
	requireNoCalls(t, fake)
}

// --- group creation -----------------------------------------------------

// TestGroupsCreateRejectsInvalidInput checks every validation rule and proves
// that WhatsApp is not contacted for a refused body.
func TestGroupsCreateRejectsInvalidInput(t *testing.T) {
	longName := strings.Repeat("a", maxGroupNameLength+1)

	cases := []struct {
		name    string
		body    string
		message string
	}{
		{"missing name", `{"participants":["491700000002"]}`, "name is required"},
		{"blank name", `{"name":"   ","participants":["491700000002"]}`, "name is required"},
		{"name too long", `{"name":"` + longName + `","participants":["491700000002"]}`, "at most 25 characters"},
		{"missing participants", `{"name":"Team","participants":[]}`, "at least one participant"},
		{"participant is no number", `{"name":"Team","participants":["49 1700 abc"]}`, `participant "49 1700 abc"`},
		{"participant is a group", `{"name":"Team","participants":["120363021800000009@g.us"]}`, "not a phone number"},
		{"broken json", `{"name":`, "Invalid request body"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeGroupClient{}
			mux := newWritableGroupsTestMux(t, fake, newFakeClock())

			rec := doGroupsRequest(mux, http.MethodPost, "/groups", tc.body)
			requireAPIError(t, rec, http.StatusBadRequest, tc.message)
			requireNoCalls(t, fake)
		})
	}
}

// TestGroupsCreateReturnsNewJID asserts the library call (name plus resolved
// participants) and the new group JID in the answer. The name sits exactly on
// the 25 character limit.
func TestGroupsCreateReturnsNewJID(t *testing.T) {
	name := strings.Repeat("a", maxGroupNameLength)
	newJID := types.NewJID("120363021800000099", types.GroupServer)
	fake := &fakeGroupClient{createInfo: &types.GroupInfo{JID: newJID}}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPost, "/groups",
		`{"name":"`+name+`","participants":["+491700000002","491700000003@s.whatsapp.net"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		JID     string `json:"jid"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.Success)
	require.Equal(t, newJID.String(), body.JID)

	require.Equal(t, []string{"CreateGroup"}, fake.methods())
	require.Equal(t, name, fake.calls[0].Text)
	require.Equal(t, []types.JID{
		types.NewJID("491700000002", types.DefaultUserServer),
		types.NewJID("491700000003", types.DefaultUserServer),
	}, fake.calls[0].Participants)
}

// TestGroupsCreateReportsRefusedParticipant proves a participant WhatsApp
// refuses is named and the answer does not claim success.
func TestGroupsCreateReportsRefusedParticipant(t *testing.T) {
	newJID := types.NewJID("120363021800000099", types.GroupServer)
	refused := types.NewJID("491700000002", types.DefaultUserServer)
	fake := &fakeGroupClient{createInfo: &types.GroupInfo{
		JID: newJID,
		Participants: []types.GroupParticipant{
			{JID: testSelfJID(), PhoneNumber: testSelfJID(), IsSuperAdmin: true},
			{JID: refused, Error: 403},
		},
	}}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPost, "/groups",
		`{"name":"Team","participants":["491700000002"]}`)
	require.Equal(t, http.StatusBadGateway, rec.Code)

	var body struct {
		Success            bool   `json:"success"`
		Message            string `json:"message"`
		JID                string `json:"jid"`
		FailedParticipants []struct {
			JID   string `json:"jid"`
			Error int    `json:"error"`
		} `json:"failed_participants"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.False(t, body.Success)
	require.Contains(t, body.Message, refused.String())
	require.Len(t, body.FailedParticipants, 1)
	require.Equal(t, refused.String(), body.FailedParticipants[0].JID)
	require.Equal(t, 403, body.FailedParticipants[0].Error)
}

// TestGroupsCreateMapsLibraryError maps a creation failure to 502.
func TestGroupsCreateMapsLibraryError(t *testing.T) {
	fake := &fakeGroupClient{createErr: errors.New("no servers available")}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPost, "/groups",
		`{"name":"Team","participants":["491700000002"]}`)
	requireAPIError(t, rec, http.StatusBadGateway, "no servers available")
}

// --- group update -------------------------------------------------------

type updateBody struct {
	Success bool     `json:"success"`
	Message string   `json:"message"`
	Applied []string `json:"applied"`
	Failed  []struct {
		Field  string `json:"field"`
		Reason string `json:"reason"`
	} `json:"failed"`
}

func decodeUpdateBody(t *testing.T, rec *httptest.ResponseRecorder) updateBody {
	t.Helper()
	var body updateBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), "body: %s", rec.Body.String())
	return body
}

// TestGroupsUpdateRejectsUnknownField refuses a body field the endpoint does
// not define, before any call.
func TestGroupsUpdateRejectsUnknownField(t *testing.T) {
	fake := &fakeGroupClient{}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPut, "/groups/"+testGroupJID, `{"subject":"x"}`)
	requireAPIError(t, rec, http.StatusBadRequest, "subject")
	requireNoCalls(t, fake)
}

// TestGroupsUpdateRejectsInvalidValues covers the invalid value classes and the
// empty body.
func TestGroupsUpdateRejectsInvalidValues(t *testing.T) {
	longName := strings.Repeat("a", maxGroupNameLength+1)

	cases := []struct {
		name    string
		body    string
		message string
	}{
		{"empty name", `{"name":""}`, "name must not be empty"},
		{"blank name", `{"name":"   "}`, "name must not be empty"},
		{"name too long", `{"name":"` + longName + `"}`, "at most 25 characters"},
		{"invalid ephemeral", `{"ephemeral":"1h"}`, "ephemeral must be one of"},
		{"empty body", `{}`, "at least one of"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeGroupClient{}
			mux := newWritableGroupsTestMux(t, fake, newFakeClock())

			rec := doGroupsRequest(mux, http.MethodPut, "/groups/"+testGroupJID, tc.body)
			requireAPIError(t, rec, http.StatusBadRequest, tc.message)
			requireNoCalls(t, fake)
		})
	}
}

// TestGroupsUpdateAllApplied applies every field, asserts the call order and
// the applied list.
func TestGroupsUpdateAllApplied(t *testing.T) {
	fake := &fakeGroupClient{}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPut, "/groups/"+testGroupJID, `{
		"name":"Neu",
		"description":"Weekly sync",
		"announce":true,
		"locked":true,
		"join_approval":false,
		"ephemeral":"24h"
	}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	body := decodeUpdateBody(t, rec)
	require.True(t, body.Success)
	require.Equal(t, []string{"name", "description", "announce", "locked", "join_approval", "ephemeral"}, body.Applied)
	require.Empty(t, body.Failed)

	require.Equal(t, []string{
		"SetGroupName",
		"SetGroupTopic",
		"SetGroupAnnounce",
		"SetGroupLocked",
		"SetGroupJoinApprovalMode",
		"SetDisappearingTimer",
	}, fake.methods())
	require.Equal(t, groupJIDNoTest(), fake.calls[0].JID)
	require.True(t, fake.calls[2].Flag)
	require.True(t, fake.calls[3].Flag)
	require.False(t, fake.calls[4].Flag)
	require.Equal(t, 24*time.Hour, fake.calls[5].Timer)
}

// TestGroupsUpdatePartialFailure reports the applied and the failed field and
// never claims overall success.
func TestGroupsUpdatePartialFailure(t *testing.T) {
	fake := &fakeGroupClient{topicErr: errors.New("topic id mismatch")}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPut, "/groups/"+testGroupJID,
		`{"name":"Neu","description":"Weekly sync"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	body := decodeUpdateBody(t, rec)
	require.False(t, body.Success)
	require.Equal(t, []string{"name"}, body.Applied)
	require.Len(t, body.Failed, 1)
	require.Equal(t, "description", body.Failed[0].Field)
	require.Contains(t, body.Failed[0].Reason, "topic id mismatch")
	require.Contains(t, body.Message, "1 of 2")
}

// TestGroupsUpdateAllFailedMapsStatus answers the mapped error status when no
// field changed; a permission refusal becomes 403.
func TestGroupsUpdateAllFailedMapsStatus(t *testing.T) {
	fake := &fakeGroupClient{nameErr: whatsmeow.ErrIQForbidden}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPut, "/groups/"+testGroupJID, `{"name":"Neu"}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	body := decodeUpdateBody(t, rec)
	require.False(t, body.Success)
	require.Empty(t, body.Applied)
	require.Len(t, body.Failed, 1)
	require.Equal(t, "name", body.Failed[0].Field)
}

// TestGroupsUpdateDescriptionUsesEmptyIDs pins the topic call: the bridge sends
// empty previous and new IDs and lets the library work out the current state.
func TestGroupsUpdateDescriptionUsesEmptyIDs(t *testing.T) {
	fake := &fakeGroupClient{}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPut, "/groups/"+testGroupJID, `{"description":"Weekly sync"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Equal(t, []string{"SetGroupTopic"}, fake.methods())
	require.Empty(t, fake.calls[0].PreviousID)
	require.Empty(t, fake.calls[0].NewID)
	require.Equal(t, "Weekly sync", fake.calls[0].Text)
}

// --- profile about ------------------------------------------------------

// TestProfileAboutSetsText sets the text and returns what was accepted.
func TestProfileAboutSetsText(t *testing.T) {
	fake := &fakeGroupClient{}
	mux := newWritableGroupsTestMux(t, fake, newFakeClock())

	rec := doGroupsRequest(mux, http.MethodPut, "/profile/about", `{"about":"Available 9 to 17"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Success bool   `json:"success"`
		About   string `json:"about"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.Success)
	require.Equal(t, "Available 9 to 17", body.About)

	require.Equal(t, []string{"SetStatusMessage"}, fake.methods())
	require.Equal(t, "Available 9 to 17", fake.calls[0].Text)
}

// TestProfileAboutRejectsEmpty refuses an empty or blank text.
func TestProfileAboutRejectsEmpty(t *testing.T) {
	for _, payload := range []string{`{"about":""}`, `{"about":"   "}`, `{}`} {
		fake := &fakeGroupClient{}
		mux := newWritableGroupsTestMux(t, fake, newFakeClock())

		rec := doGroupsRequest(mux, http.MethodPut, "/profile/about", payload)
		requireAPIError(t, rec, http.StatusBadRequest, "about must not be empty")
		requireNoCalls(t, fake)
	}
}

// --- safety gates -------------------------------------------------------

// TestWriteEndpointsRefuseWhenReadOnly covers every new write route: 403 with a
// JSON error, no library call, while the read route keeps answering.
func TestWriteEndpointsRefuseWhenReadOnly(t *testing.T) {
	writes := []struct {
		method string
		target string
		body   string
	}{
		{http.MethodPost, "/groups", `{"name":"Team","participants":["491700000002"]}`},
		{http.MethodPut, "/groups/" + testGroupJID, `{"announce":true}`},
		{http.MethodPut, "/profile/about", `{"about":"Available 9 to 17"}`},
	}

	for _, route := range writes {
		t.Run(route.method+" "+route.target, func(t *testing.T) {
			fake := &fakeGroupClient{groupInfo: testGroupInfo()}
			t.Setenv("READ_ONLY", "true")

			rec := doGroupsRequest(newGroupsTestMux(fake, newFakeClock()), route.method, route.target, route.body)
			requireAPIError(t, rec, http.StatusForbidden, "READ_ONLY")
			requireNoCalls(t, fake)

			rec = doGroupsRequest(newGroupsTestMux(fake, newFakeClock()), http.MethodGet, "/groups/"+testGroupJID, "")
			require.Equal(t, http.StatusOK, rec.Code, "reads stay available in read-only mode")
		})
	}
}

// TestWriteBudgetRefusesBurstAndRecovers covers the shared budget: a burst above
// the limit is refused with Retry-After, the delay is honoured, and reads are
// never paced.
func TestWriteBudgetRefusesBurstAndRecovers(t *testing.T) {
	fake := &fakeGroupClient{groupInfo: testGroupInfo(), createInfo: &types.GroupInfo{
		JID: types.NewJID("120363021800000099", types.GroupServer),
	}}
	clock := newFakeClock()
	mux := newWritableGroupsTestMux(t, fake, clock)

	create := func(name string) *httptest.ResponseRecorder {
		return doGroupsRequest(mux, http.MethodPost, "/groups",
			`{"name":"`+name+`","participants":["491700000002"]}`)
	}

	require.Equal(t, http.StatusOK, create("one").Code)
	require.Equal(t, http.StatusOK, create("two").Code)

	// Third write inside the window: budget exhausted, one token refills in
	// 6 seconds at 10 writes per minute.
	rec := create("three")
	requireAPIError(t, rec, http.StatusTooManyRequests, "Write budget exhausted")
	require.Equal(t, "6", rec.Header().Get("Retry-After"))

	// Reads are not paced.
	require.Equal(t, http.StatusOK, doGroupsRequest(mux, http.MethodGet, "/groups/"+testGroupJID, "").Code)

	// Still too early.
	clock.Advance(5 * time.Second)
	require.Equal(t, http.StatusTooManyRequests, create("four").Code)

	// After the stated delay a write succeeds again.
	clock.Advance(time.Second)
	require.Equal(t, http.StatusOK, create("five").Code, "a call after Retry-After must succeed")
}

// TestWriteBudgetRefillAndCap pins the bucket arithmetic with the injected
// clock.
func TestWriteBudgetRefillAndCap(t *testing.T) {
	clock := newFakeClock()
	budget := newWriteBudget(10, clock.Now)

	for i := 0; i < writeBudgetBurst; i++ {
		ok, _ := budget.reserve()
		require.True(t, ok, "burst token %d", i)
	}
	ok, retryAfter := budget.reserve()
	require.False(t, ok)
	require.Equal(t, 6, retryAfter)

	clock.Advance(3 * time.Second)
	ok, retryAfter = budget.reserve()
	require.False(t, ok)
	require.Equal(t, 3, retryAfter)

	clock.Advance(3 * time.Second)
	ok, _ = budget.reserve()
	require.True(t, ok, "a token must be back after the stated seconds")

	// A long idle period refills up to the burst, never beyond it.
	clock.Advance(24 * time.Hour)
	for i := 0; i < writeBudgetBurst; i++ {
		ok, _ = budget.reserve()
		require.True(t, ok)
	}
	ok, _ = budget.reserve()
	require.False(t, ok, "the bucket must not exceed the burst")
}

// TestWriteBudgetPerMinEnv covers WRITE_BUDGET_PER_MIN: default, override and
// invalid values.
func TestWriteBudgetPerMinEnv(t *testing.T) {
	cases := map[string]int{
		"":    defaultWriteBudgetPerMin,
		"30":  30,
		"1":   1,
		"abc": defaultWriteBudgetPerMin,
		"0":   defaultWriteBudgetPerMin,
		"-5":  defaultWriteBudgetPerMin,
	}
	for raw, want := range cases {
		t.Setenv("WRITE_BUDGET_PER_MIN", raw)
		require.Equal(t, want, writeBudgetPerMin(), "value %q", raw)
	}
}
