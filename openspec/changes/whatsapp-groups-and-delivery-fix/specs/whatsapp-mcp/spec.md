# Spec Delta

## Purpose

The MCP tool surface this repository publishes. It defines which group and
profile operations a connected agent can see, which of them disappear in
read-only mode, and how the bridge's answers and errors reach the model without
being smoothed over.

## ADDED Requirements

### Requirement: Group read tool

The server SHALL always register a `get_group` tool, independent of
`READ_ONLY`. It SHALL accept a group JID and SHALL return the group's name,
description, `announce`, `locked`, `join_approval`, `ephemeral` seconds and its
participants with JID, phone number when known, role and whether it is the
account itself.

#### Scenario: Read a group

- **WHEN** the model calls `get_group` with a group JID
- **THEN** the result contains the name, the description and the participants

#### Scenario: Read-only bridge

- **WHEN** `READ_ONLY` is enabled
- **THEN** `get_group` is registered and answers

#### Scenario: Unknown group

- **WHEN** the bridge answers `404` for the JID
- **THEN** the tool reports an error naming the JID and does not return an
  empty group

### Requirement: Group and profile write tools

When `READ_ONLY` is disabled the server SHALL additionally register
`create_group`, `update_group` and `set_profile_about`. When `READ_ONLY` is
enabled none of these three SHALL be registered, so a model cannot select them.

#### Scenario: Write mode

- **WHEN** `READ_ONLY` is disabled
- **THEN** `create_group`, `update_group` and `set_profile_about` appear in the
  tool list

#### Scenario: Read-only mode

- **WHEN** `READ_ONLY` is enabled
- **THEN** none of the three write tools appears in the tool list
- **AND** the server logs that they were left out

### Requirement: Write tool inputs

`create_group` SHALL take a name and a non-empty list of participants as JIDs
or international phone numbers and SHALL return the new group JID.
`update_group` SHALL take a group JID plus any subset of name, description,
`announce`, `locked`, `join_approval` and `ephemeral`. `set_profile_about`
SHALL take one non-empty text.

#### Scenario: Create with phone numbers

- **WHEN** the model calls `create_group` with a name and two international
  phone numbers
- **THEN** the tool creates the group and returns its JID

#### Scenario: Update only the description

- **WHEN** the model calls `update_group` with a JID and a description
- **THEN** only the description is sent and the result names that field as
  applied

#### Scenario: Empty participants

- **WHEN** the model calls `create_group` without participants
- **THEN** the tool returns an input error and no group is created

### Requirement: Bridge answers are passed through faithfully

A tool SHALL report the bridge's refusal as an error, never as success. A `403`
(read-only or not an administrator), `404` (unknown group), `429` (pace) and
`502` (WhatsApp-side failure) SHALL each produce an error whose text names the
cause, and a partially applied group update SHALL list the fields that failed.

#### Scenario: Administrator required

- **WHEN** the bridge answers `403` for a group update
- **THEN** the tool returns an error that says the account is not allowed to
  make that change

#### Scenario: Pacing

- **WHEN** the bridge answers `429` with `Retry-After: 3`
- **THEN** the tool returns an error that names the wait in seconds

#### Scenario: Partial update

- **WHEN** the bridge reports the name as applied and the description as failed
- **THEN** the tool result names both outcomes and does not claim success
