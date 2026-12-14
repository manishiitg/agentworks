package agycli

import (
	"context"
	"database/sql"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

const agyACPSystemPromptMetaKey = "acp_system_prompt"

// agyACPLoadedSystemPrompt reads the base system prompt persisted inside agy's
// native conversation store (trajectory_metadata_blob -> acp_system_prompt)
// when session/new originally created the conversation.
//
// Returns (value, true) when the conversation metadata blob was read cleanly
// (value is "" if the conversation has no persisted acp_system_prompt), and
// ("", false) when the conversation store could not be read.
func agyACPLoadedSystemPrompt(home, session string) (string, bool) {
	if home == "" || session == "" {
		return "", false
	}
	path, info, err := agyACPConversationFile(home, session)
	if err != nil || info == nil {
		return "", false
	}
	db, err := agyACPOpenLog(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = db.Close() }()

	var blob []byte
	err = db.QueryRowContext(context.Background(), `SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`).Scan(&blob)
	if err == sql.ErrNoRows {
		err = db.QueryRowContext(context.Background(), `SELECT data FROM trajectory_metadata_blob LIMIT 1`).Scan(&blob)
	}
	if err != nil {
		return "", false
	}
	if val, found := agyProtoMapStringValue(blob, agyACPSystemPromptMetaKey, 0); found {
		return val, true
	}
	return "", true
}

// agyProtoMapStringValue walks length-delimited protobuf submessages up to a
// bounded depth to locate a map<string, string> entry (field 1 = key, field 2
// = value) matching targetKey.
func agyProtoMapStringValue(msg []byte, targetKey string, depth int) (string, bool) {
	if len(msg) == 0 || depth > 8 {
		return "", false
	}
	var (
		hasKey      bool
		keyBytes    []byte
		hasVal      bool
		valBytes    []byte
		otherFields bool
		submsgs     [][]byte
	)
	rest := msg
	for len(rest) > 0 {
		num, typ, n := protowire.ConsumeTag(rest)
		if n < 0 {
			return "", false
		}
		rest = rest[n:]
		switch typ {
		case protowire.BytesType:
			chunk, m := protowire.ConsumeBytes(rest)
			if m < 0 {
				return "", false
			}
			rest = rest[m:]
			if num == 1 && !hasKey {
				hasKey, keyBytes = true, chunk
			} else if num == 2 && !hasVal {
				hasVal, valBytes = true, chunk
			} else {
				otherFields = true
			}
			if len(chunk) > 0 {
				submsgs = append(submsgs, chunk)
			}
		default:
			m := protowire.ConsumeFieldValue(num, typ, rest)
			if m < 0 {
				return "", false
			}
			rest = rest[m:]
			otherFields = true
		}
	}
	if !otherFields && hasKey && hasVal && string(keyBytes) == targetKey && utf8.Valid(valBytes) {
		return string(valBytes), true
	}
	for _, sub := range submsgs {
		if val, ok := agyProtoMapStringValue(sub, targetKey, depth+1); ok {
			return val, true
		}
	}
	return "", false
}
