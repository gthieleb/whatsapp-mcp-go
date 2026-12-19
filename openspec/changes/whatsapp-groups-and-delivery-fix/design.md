# Design

## Context

See `proposal.md` for motivation and `specs/` for the required behaviour.

The bridge is one Go package in `whatsapp-bridge/` with the HTTP routes declared
inline in `startRESTServer` and the WhatsApp client (`*whatsmeow.Client`) passed
as a concrete pointer to every handler. Two tests exist today
(`contacts_test.go`, `pairing_test.go`) and both drive `httptest` against a real
SQLite store; neither needs a WhatsApp connection, which is why the group work
needs a seam that the current signatures do not offer.

The pinned library is `go.mau.fi/whatsmeow v0.0.0-20260929112325-8b41cfe6d9c4`.
It provides `CreateGroup`, `GetGroupInfo`, `SetGroupName`, `SetGroupTopic`,
`SetGroupAnnounce`, `SetGroupLocked`, `SetGroupJoinApprovalMode`,
`SetDisappearingTimer` and `SetStatusMessage`. `SetGroupDescription` exists but
is marked deprecated as a duplicate of `SetGroupTopic`. Group names are limited
to 25 characters; a longer name fails with `406` at the server.

## Goals / Non-Goals

**Goals**

- A webhook body any RFC 3339 JSON decoder accepts, and a failure that is
  visible instead of silent.
- Group read, create and update plus the profile text, at the same level of
  care as `/send` (read-only switch, token, JSON errors).
- Handlers testable without WhatsApp and without a live account.

**Non-Goals**

- Reworking the existing `/send` path or its response shape.
- Retrying a failed webhook inside the bridge; the consumer's poll already
  covers a gap, and a retry loop here would need its own bounds and metrics.
- Status posts (stories), group photos, profile photos, communities.
- Participant management beyond what `GET /groups/{jid}` reports.

## Decisions

### D1: Webhook timestamp is RFC 3339 in UTC

`msg.Info.Timestamp.UTC().Format(time.RFC3339Nano)` is written into the payload.

Alternative considered: keep Go's rendering and teach the consumer to parse it.
Rejected: the consumer's contract is a standard JSON timestamp, and any other
consumer would inherit the same defect. The format change is observable, so it
is called out in the proposal as a wire change.

### D2: Delivery failures are counted in the existing state object

`wastate.State` already carries `connected`, `logged_in`, `pairing_required`,
`qr_stale` and `wa_version`. A consecutive-failure counter belongs there too,
exposed through `/auth/status` as `webhook_failures`; the send path increments
it on any non-2xx or transport error and resets it on success.

Alternative considered: a Prometheus endpoint. Rejected: the bridge has no
metrics surface today and the consumer only needs a health signal.

### D3: A narrow client interface makes the handlers testable

The group and profile handlers take an interface with just the methods they
use, and `*whatsmeow.Client` satisfies it unchanged. Tests supply a fake that
records calls and returns scripted results, so a handler test can assert which
library call was made and what the HTTP answer was.

Alternative considered: start a real client against a test account. Rejected:
not reproducible, risks the number.

### D4: The description is the group topic

Reading uses `GroupInfo.Topic`. Writing uses `SetGroupTopic(jid, "", "", text)`
and lets the library fetch the current topic ID and generate a new one, which is
what the deprecated `SetGroupDescription` did internally. Passing empty IDs
keeps the bridge out of WhatsApp's optimistic-concurrency details; if another
administrator changes the topic at the same moment, WhatsApp rejects the write
and the field is reported as failed.

### D5: One write budget per account, shared by the new endpoints

A token bucket with a refill of 10 writes per minute and a burst of 2, overridable
via `WRITE_BUDGET_PER_MIN`. Above the budget the answer is `429` with
`Retry-After` in whole seconds. `/send` keeps its current behaviour: the stack
already has an outbound throttle change for that path, and mixing both would
make the limit unattributable.

Alternative considered: pace inside the MCP server only. Rejected: the HTTP
endpoints are reachable on their own, so the limit has to sit in the bridge.

### D6: Partial group updates report per-field outcomes

Fields are applied one after another, collecting `applied` and `failed` entries;
the answer is `200` when at least one field changed, and the mapped error status
when none did. Each failed entry names the field and the reason.

Alternative considered: `207 Multi-Status`. Rejected: the existing clients
handle a single status and would need a second code path for one endpoint.

### D7: Response and error envelope stays in the house style

Success and error bodies keep `success` and `message`, matching
`SendMessageResponse`, and add arrays only where the spec requires them. Error
codes follow the spec: `400` input, `401` token, `403` read-only or permission,
`404` unknown group, `429` pacing, `502` WhatsApp-side failure.

### D8: MCP write tools are gated exactly like the send tools

`get_group` is registered unconditionally. `create_group`, `update_group` and
`set_profile_about` sit in the same `if IsReadOnly()` branch as `send_message`,
so a read-only bridge never advertises them. The handlers translate the bridge's
status codes into error text and never turn a refusal into a success.

### D9: The webhook contract is tested from the consumer's side

A test decodes the generated body into a struct that mirrors the consumer's
field types, including a `time.Time` for `timestamp`, so a format regression
fails here rather than in the other repository. A second test drives a fake
receiver that answers `400` and asserts the counter and the log line.

## Risks / Trade-offs

- **Group automation invites platform sanctions** → the budget (D5) bounds the
  rate, errors are surfaced instead of retried, and group creation stays an
  explicit caller action. This lowers the risk, it does not remove it.
- **Read-only is the stack default** → the new write tools stay invisible until
  the stack explicitly enables writes, so the change is inert for the current
  test setup. That is intended, and the stack change that flips it is separate.
- **The library drifts** (`SetGroupTopic` signature, deprecated
  `SetGroupDescription`) → the pin stays, the seam (D3) keeps tests independent
  of signatures, and a library upgrade is its own change.
- **Wire change for the webhook** → any consumer that parsed the old string
  breaks. Ours expects RFC 3339 and is currently broken, so the change fixes the
  only known consumer; this is stated in the proposal.
- **Partial updates can look like success** → D6 makes `200` mean "something
  changed" and always carries the failed fields.

## Migration Plan

1. Publish a new image tag from this repository.
2. Bump the tag in the stack repository (`agent-mvp-stack`) in its own change.
3. Rollback is the previous tag; the webhook format then reverts to the
   unparseable one, which the consumer's poll already survives.

No database change is needed: the chats table keeps its columns, and the group
description is fetched live rather than stored.
