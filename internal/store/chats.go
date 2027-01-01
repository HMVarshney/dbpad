package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Chats are kept until the user deletes them. They contain query results, so the store is opened with secure_delete.
const chatSchema = `
create table if not exists chats (
	id text primary key,
	title text not null,
	provider text not null default 'anthropic',
	model text not null,
	context_tokens integer not null default 0,
	updated_at integer not null
);
create table if not exists chat_turns (
	chat_id text not null,
	position integer not null,
	question text not null,
	provider text not null default 'anthropic',
	messages text not null,
	events text not null,
	primary key (chat_id, position)
);
`

// ErrChatNotFound is returned for a chat that was deleted or never existed.
var ErrChatNotFound = errors.New("this chat no longer exists")

// Chat is one saved chat.
type Chat struct {
	ID    string
	Title string
	// Provider and Model answer the next question.
	Provider string
	Model    string
	// ContextTokens is the size of the chat after its last answer.
	ContextTokens int64
	UpdatedAt     time.Time
}

// ChatTurn is a question with its complete answer.
type ChatTurn struct {
	Question string
	// Provider answered it and decides the format of Messages.
	Provider string
	// Messages is a JSON array of what goes to the model, kept byte for byte.
	Messages json.RawMessage
	// Events is a JSON array of what is shown.
	Events json.RawMessage
}

// CreateChat saves a chat without turns.
func (store *Store) CreateChat(ctx context.Context, chat Chat) error {
	_, err := store.database.ExecContext(ctx, `insert into chats (id, title, provider, model, updated_at) values (?, ?, ?, ?, ?)`,
		chat.ID, chat.Title, chat.Provider, chat.Model, chat.UpdatedAt.UnixMilli())
	return err
}

const chatColumns = `select id, title, provider, model, context_tokens, updated_at from chats `

func scanChat(scan func(targets ...any) error) (Chat, error) {
	var chat Chat
	var updatedAtMillis int64
	err := scan(&chat.ID, &chat.Title, &chat.Provider, &chat.Model, &chat.ContextTokens, &updatedAtMillis)
	chat.UpdatedAt = time.UnixMilli(updatedAtMillis)
	return chat, err
}

// ListChats returns the chats, the last used first. One without an answer is listed only when includeEmpty accepts it.
func (store *Store) ListChats(ctx context.Context, includeEmpty func(chatID string) bool) ([]Chat, error) {
	rows, err := store.database.QueryContext(ctx, `select id, title, provider, model, context_tokens, updated_at,
		exists (select 1 from chat_turns where chat_id = chats.id) from chats order by updated_at desc, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	chats := []Chat{}
	for rows.Next() {
		var hasTurns bool
		chat, err := scanChat(func(targets ...any) error { return rows.Scan(append(targets, &hasTurns)...) })
		if err != nil {
			return nil, err
		}
		if hasTurns || includeEmpty(chat.ID) {
			chats = append(chats, chat)
		}
	}
	return chats, rows.Err()
}

// ChatWithTurns returns a chat and its turns in order.
func (store *Store) ChatWithTurns(ctx context.Context, chatID string) (Chat, []ChatTurn, error) {
	chat, err := scanChat(store.database.QueryRowContext(ctx, chatColumns+`where id = ?`, chatID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Chat{}, nil, ErrChatNotFound
	}
	if err != nil {
		return Chat{}, nil, err
	}
	rows, err := store.database.QueryContext(ctx, `select question, provider, messages, events from chat_turns where chat_id = ? order by position`, chatID)
	if err != nil {
		return Chat{}, nil, err
	}
	defer rows.Close()
	turns := []ChatTurn{}
	for rows.Next() {
		var turn ChatTurn
		var messages, events string
		if err := rows.Scan(&turn.Question, &turn.Provider, &messages, &events); err != nil {
			return Chat{}, nil, err
		}
		turn.Messages, turn.Events = json.RawMessage(messages), json.RawMessage(events)
		turns = append(turns, turn)
	}
	return chat, turns, rows.Err()
}

// AddChatTurn appends a turn; a chat deleted in the meantime stays deleted.
func (store *Store) AddChatTurn(ctx context.Context, chatID string, turn ChatTurn, contextTokens int64, answeredAt time.Time) error {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Rollback() }()
	updated, err := transaction.ExecContext(ctx, `update chats set context_tokens = ?, updated_at = ? where id = ?`, contextTokens, answeredAt.UnixMilli(), chatID)
	if err != nil {
		return err
	}
	if changedRows, err := updated.RowsAffected(); err != nil || changedRows == 0 {
		return errors.Join(ErrChatNotFound, err)
	}
	if _, err := transaction.ExecContext(ctx, `insert into chat_turns (chat_id, position, question, provider, messages, events)
		values (?, (select count(*) from chat_turns where chat_id = ?), ?, ?, ?, ?)`, chatID, chatID, turn.Question, turn.Provider, string(turn.Messages), string(turn.Events)); err != nil {
		return err
	}
	return transaction.Commit()
}

// UpdateChat changes the title, or the provider and model; "" leaves one as it is.
func (store *Store) UpdateChat(ctx context.Context, chatID string, title string, provider string, model string) error {
	updated, err := store.database.ExecContext(ctx, `update chats set title = iif(? = '', title, ?), provider = iif(? = '', provider, ?),
		model = iif(? = '', model, ?) where id = ?`, title, title, provider, provider, model, model, chatID)
	if err != nil {
		return err
	}
	if changedRows, err := updated.RowsAffected(); err != nil || changedRows == 0 {
		return errors.Join(ErrChatNotFound, err)
	}
	return nil
}

// DeleteChat removes a chat and overwrites what it held, in the file and in its write-ahead log.
func (store *Store) DeleteChat(ctx context.Context, chatID string) error {
	return store.deleteChats(ctx, `id = ?`, chatID)
}

// DeleteEmptyChats removes chats whose first question was never answered.
func (store *Store) DeleteEmptyChats(ctx context.Context) error {
	return store.deleteChats(ctx, `id not in (select chat_id from chat_turns)`)
}

func (store *Store) deleteChats(ctx context.Context, condition string, arguments ...any) error {
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Rollback() }()
	deleted, err := transaction.ExecContext(ctx, `delete from chats where `+condition, arguments...)
	if err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, `delete from chat_turns where chat_id not in (select id from chats)`); err != nil {
		return err
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	if deletedRows, err := deleted.RowsAffected(); err != nil || deletedRows == 0 {
		return err
	}
	_, err = store.database.ExecContext(ctx, `pragma wal_checkpoint(truncate)`)
	return err
}
