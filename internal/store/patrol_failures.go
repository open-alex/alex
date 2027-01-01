package store

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// PatrolFailure identifies the device event without carrying its report or
// any of the owner's words. A session may fail more than once and later finish.
type PatrolFailure struct {
	ThreadID  domain.ThreadID
	ChatID    domain.ChatID
	SessionID domain.SessionID
	MessageID domain.MessageID
	NodeID    domain.NodeID
	Harness   domain.HarnessKind
	Class     domain.ErrorClass
	At        time.Time
	Feishu    bool
}

// An instruction can change device commands after a quota handoff. PreviousID
// only recognizes a matching message committed before the ID format changed.
type FailureCommand struct {
	Instruction string
	Wire        string
	PreviousID  domain.MessageID
}

// Keep the category separate from domain.Message. Ordinary callers can write
// any text, even a quoted error, without being able to classify it as an event.
func (s *Store) AppendDeviceFailure(ctx context.Context, m domain.Message, class domain.ErrorClass) (domain.Message, error) {
	return s.AppendCommandFailure(ctx, m, class, FailureCommand{})
}

func (s *Store) AppendCommandFailure(ctx context.Context, m domain.Message, class domain.ErrorClass, command FailureCommand) (domain.Message, error) {
	if m.SenderType != "system" || m.Direction != "outbound" || m.SenderID == "" ||
		m.ExternalMsgID != "" || !knownFailure(class) {
		class = ""
	}
	if old := command.PreviousID; old != "" && old != m.ID {
		var replay bool
		err := s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=? AND chat_id=? AND thread_id=? AND session_id=?
 AND sender_type='system' AND direction='outbound' AND sender_id=? AND external_msg_id=''
 AND error_instruction='' AND error_command='' AND (error_class IS NULL OR error_class=?) AND content=?)`,
			old, m.ChatID, m.ThreadID, m.SessionID, m.SenderID, class, m.Content).Scan(&replay)
		if err != nil || replay {
			m.ID = old
			return m, err
		}
	}
	out, err := appendMessageWithClass(ctx, s.writer, m, class, command)
	if err != nil && m.ID != "" {
		// A device repeats the event when it did not hear the acknowledgement.
		// Only a matching report already committed under that ID counts.
		var present bool
		if e := s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=? AND chat_id=? AND thread_id=? AND session_id=?
 AND sender_type='system' AND direction='outbound' AND sender_id=? AND external_msg_id='' AND error_instruction=? AND error_command=?
 AND (error_class=? OR (error_class IS NULL AND content=?)))`,
			m.ID, m.ChatID, m.ThreadID, m.SessionID, m.SenderID, command.Instruction, command.Wire, class, m.Content).Scan(&present); e == nil && present {
			return out, nil
		}
	}
	return out, err
}

func knownFailure(c domain.ErrorClass) bool {
	switch c {
	case domain.ErrAuthInvalid, domain.ErrAPI5xx, domain.ErrUnreachable, domain.ErrModel, domain.ErrProtocol, domain.ErrNotRun,
		domain.ErrNoWorkdir, domain.ErrNotReady, domain.ErrTimeout, domain.ErrPolicyBlocked, domain.ErrTooLarge, domain.ErrImageTooLarge:
		return true
	}
	return c.Limited()
}

// Only the bounded header from an older writer crosses the database boundary.
// The current writer sets error_class even for an unclassified message ("").
var oldFailure = regexp.MustCompile(`^([a-z0-9_]+)( resets=[0-9]+)?( pending-copy)?$`)

// Match each report to its own session, never to the latest session or the
// conversation's current status. Where there is a delivery, its input and
// proof belong to that turn, not a later one that reused the session. Only
// unkeyed legacy events search by order. A missing input shadows an earlier
// valid one, but cannot invalidate reports from before that delivery began.
const patrolFailuresSQL = `SELECT m.thread_id,m.chat_id,m.session_id,m.id,s.node_id,s.harness,m.created_at,c.channel='feishu',
 m.error_class IS NULL, CASE WHEN m.error_class IS NOT NULL THEN substr(m.error_class,1,64)
 WHEN substr(m.content,1,8)='[error: ' THEN substr(m.content,9,max(0,instr(substr(m.content,9,64),']')-1)) ELSE '' END
 FROM messages m JOIN sessions s ON s.id=m.session_id AND s.thread_id=m.thread_id
 JOIN threads t ON t.id=m.thread_id AND t.chat_id=m.chat_id JOIN chats c ON c.id=t.chat_id
 LEFT JOIN instructions i ON i.id=coalesce(nullif(m.error_instruction,''),(
   SELECT x.id FROM instructions x LEFT JOIN messages a ON a.id=json_extract(x.item,'$.input_message_id')
   WHERE x.session_id=m.session_id AND (a.rowid<m.rowid OR
     (a.id IS NULL AND rtrim(coalesce(json_extract(x.item,'$.started_at'),json_extract(x.item,'$.enqueued_at'),''),'Z')<=rtrim(m.created_at,'Z')))
   ORDER BY x.rowid DESC LIMIT 1))
 LEFT JOIN messages u ON u.id=json_extract(i.item,'$.input_message_id')
 WHERE m.sender_type='system' AND m.direction='outbound' AND m.recalled=0 AND m.error_class IS NOT ''
 AND rtrim(m.created_at,'Z')>=? AND rtrim(m.created_at,'Z')<?
 AND m.sender_id=s.harness AND s.harness<>'' AND s.node_id<>'' AND m.external_msg_id=''
 AND t.archived_at='' AND c.trust_domain='owner' AND trim(c.external_chat_id) NOT LIKE 'ext:%'
 AND c.external_chat_id NOT LIKE '%:unverified'
 AND (t.begun_by IN ('owner','schedule','alex') OR (t.begun_by='' AND c.channel='web' AND
   (SELECT w.value='web' AND u.recalled=0 FROM messages u LEFT JOIN system_state w ON w.key='owner-word:'||u.id
    WHERE u.thread_id=t.id AND u.sender_type='user' AND u.rowid<m.rowid ORDER BY u.rowid DESC LIMIT 1)))
 AND ((m.error_instruction='' AND m.error_command='' AND NOT EXISTS(SELECT 1 FROM instructions x WHERE x.session_id=m.session_id))
   OR (i.session_id=m.session_id AND i.node_id=s.node_id AND json_extract(i.item,'$.thread_id')=m.thread_id
   AND ((m.error_instruction='' AND m.error_command='') OR (m.error_instruction<>'' AND
     m.error_command=coalesce(nullif(json_extract(i.item,'$.quota_command'),''),nullif(json_extract(i.item,'$.command_id'),''),i.id)))
   AND u.thread_id=m.thread_id AND u.chat_id=m.chat_id AND u.rowid<m.rowid AND u.recalled=0
   AND (u.sender_type='user' OR (u.sender_type='system' AND u.sender_id='hub-control'))
   AND i.delivery NOT IN ('','queued','interrupted','left') AND json_extract(i.item,'$.stop_requested_at') IS NULL
   AND json_extract(i.item,'$.proved')=1 AND NOT coalesce(json_extract(i.item,'$.others'),0)))
 ORDER BY rtrim(m.created_at,'Z') DESC,m.rowid DESC`

// PatrolFailures returns errors in [since, until). The Hub still has to
// verify the current private chat binding before aggregating these events.
func (s *Store) PatrolFailures(ctx context.Context, since, until time.Time) ([]PatrolFailure, error) {
	key := func(t time.Time) string { return strings.TrimSuffix(t.UTC().Format(time.RFC3339Nano), "Z") }
	rows, err := s.reader.QueryContext(ctx, patrolFailuresSQL, key(since), key(until))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var failures []PatrolFailure
	for rows.Next() {
		var f PatrolFailure
		var at, tag string
		var legacy bool
		if err := rows.Scan(&f.ThreadID, &f.ChatID, &f.SessionID, &f.MessageID, &f.NodeID, &f.Harness, &at, &f.Feishu, &legacy, &tag); err != nil {
			return nil, err
		}
		if legacy {
			match := oldFailure.FindStringSubmatch(tag)
			if match == nil {
				continue
			}
			tag = match[1]
		}
		f.Class, f.At = domain.ErrorClass(tag), parseTime(at)
		if knownFailure(f.Class) && !f.Class.Limited() && !f.At.IsZero() {
			failures = append(failures, f)
		}
	}
	return failures, rows.Err()
}
