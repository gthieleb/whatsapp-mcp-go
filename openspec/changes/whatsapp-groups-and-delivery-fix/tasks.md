# Tasks

## 1. Webhook delivery

- [x] 1.1 Write the webhook `timestamp` as `msg.Info.Timestamp.UTC().Format(time.RFC3339Nano)`; verify with a unit test that a fixed timestamp comes out as `2026-12-18T21:34:48.603Z`-style RFC 3339 and a non-UTC input converts to UTC
- [x] 1.2 Add a contract test that decodes the generated payload into a struct mirroring the consumer's fields, `timestamp` as `time.Time`, and asserts the decode succeeds
- [x] 1.3 Check the response status in the webhook sender: on any non-2xx or transport error log a warning naming status and message id, and count the failure; verify with a fake receiver that answers `400` and then `200`
- [x] 1.4 Expose consecutive webhook failures as `webhook_failures` in `/auth/status` and reset the counter on success; verify with an httptest run that asserts the field goes up and back to zero
- [x] 1.5 Document the webhook payload, the timestamp format and `webhook_failures` in `README.md`; verify the section names every field the sender writes

## 2. Test seam for WhatsApp calls

- [x] 2.1 Introduce a narrow interface covering the group and profile calls the handlers need, satisfied by `*whatsmeow.Client` unchanged, and pass it to the handlers instead of the concrete client; verify `go build ./...` and the existing tests (`contacts_test.go`, `pairing_test.go`) still pass
- [x] 2.2 Add a fake implementing the interface that records calls and returns scripted results; verify it with one handler test that asserts both the recorded call and the HTTP answer

## 3. Group read

- [x] 3.1 Add `GET /groups/{jid}` returning name, description, `announce`, `locked`, `join_approval`, `ephemeral` seconds and participants with JID, phone number, role and self marker; verify a fake-backed test that asserts each field
- [x] 3.2 Map the failure cases: unknown group to `404`, WhatsApp-side failure to `502`, both as JSON with `success: false`; verify one test per case
- [x] 3.3 List the endpoint in `README.md` with a sample response; verify the sample matches the handler's field names

## 4. Group creation

- [x] 4.1 Add `POST /groups` with input validation before any WhatsApp call: name required, at most 25 characters, participants non-empty, each participant resolved through the existing JID/phone normalisation; verify one test per rejection with `400`
- [x] 4.2 Perform the creation and return the new group JID; verify a fake-backed test that asserts the library call and the JID in the answer
- [x] 4.3 Report a participant that WhatsApp refuses by name instead of claiming a created group; verify with a fake that returns a participant failure
- [x] 4.4 Document the endpoint in `README.md`; verify the documented bodies match the validation rules from 4.1

## 5. Group update

- [x] 5.1 Add `PUT /groups/{jid}` that accepts only `name`, `description`, `announce`, `locked`, `join_approval` and `ephemeral` (`off`, `24h`, `7d`, `90d`), rejecting unknown fields and invalid values with `400`; verify one test per rejection class
- [x] 5.2 Apply the present fields one after another, collect `applied` and `failed`, answer `200` when at least one changed and the mapped error status when none did; verify with fakes for the all-applied, partly-failed and all-failed cases
- [x] 5.3 Set the description through the library's topic call with empty previous and new IDs; verify the fake records exactly that call and that the current topic ID is not sent by the bridge
- [x] 5.4 Document the endpoint and its per-field result shape in `README.md`; verify the documented shape matches the handler output

## 6. Profile text

- [x] 6.1 Add `PUT /profile/about` that rejects an empty text with `400` and otherwise sets the profile text, returning the accepted text; verify a fake-backed test for both cases

## 7. Safety gates

- [x] 7.1 Answer `403` on every new write endpoint when `READ_ONLY` is enabled and leave reads working; verify a table-driven test over all new routes, including that no library call happened
- [x] 7.2 Add a per-account write budget (10 per minute, burst 2, overridable by `WRITE_BUDGET_PER_MIN`) shared by the new write endpoints, answering `429` with `Retry-After`; verify with an injected clock that a burst above the budget is refused and a call after the delay succeeds
- [x] 7.3 Document `WRITE_BUDGET_PER_MIN`, its default and the `429` behaviour in `README.md`; verify the section states the default and the retry header

## 8. MCP tools

- [x] 8.1 Register `get_group` unconditionally with input `jid` and pass the bridge's fields through; verify a test against a stub bridge that asserts the result fields
- [x] 8.2 Register `create_group` (name, participants), `update_group` (jid plus optional fields) and `set_profile_about` (text) only when `READ_ONLY` is disabled; verify the tool list in both modes by running the server's registration and asserting presence and absence
- [x] 8.3 Translate bridge refusals into tool errors: `403`, `404`, `429` with the wait in seconds, `502`, and a partial update naming applied and failed fields; verify one test per status code
- [x] 8.4 Extend the tool table in `README.md`; verify every registered tool name appears and the read-only note covers the three write tools

## 9. Integration and release

- [x] 9.1 Run `go build ./...` and `go test ./...` in `whatsapp-bridge/` and `whatsapp-mcp-server/`; verify both exit zero and record the counts
- [ ] 9.2 Smoke test against the running stack: read an existing group, create a throwaway group with one other member, set its description, read it back; verify the description matches and `/auth/status` reports `webhook_failures: 0`
- [ ] 9.3 Tag the release so `docker-publish.yml` builds the images; verify both image tags exist in the registry and the release notes name the wire change

## Workflow follow-up

- Bump the image tag in `agent-mvp-stack` in its own change, with `paths-ignore` for docs so no release pipeline fires.
- Archive this change after the smoke test.
