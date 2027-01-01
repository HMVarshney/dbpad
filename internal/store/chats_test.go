package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// A store from before chats had a provider keeps its chats, which Claude answered.
func TestChatsWithoutAProviderAreClaudes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	database, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`
		create table chats (id text primary key, title text not null, model text not null, context_tokens integer not null default 0, updated_at integer not null);
		create table chat_turns (chat_id text not null, position integer not null, question text not null, messages text not null, events text not null, primary key (chat_id, position));
		insert into chats (id, title, model, updated_at) values ('old', 'Old chat', 'claude-example', 1);
		insert into chat_turns values ('old', 0, 'hi', '[]', '[]')`); err != nil {
		t.Fatal(err)
	}
	_ = database.Close()
	for range 2 { // the second time there is nothing to add
		store, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		chat, turns, err := store.ChatWithTurns(context.Background(), "old")
		if err != nil || chat.Provider != "anthropic" || chat.Model != "claude-example" || len(turns) != 1 || turns[0].Provider != "anthropic" {
			t.Errorf("chat %+v, turns %+v, %v", chat, turns, err)
		}
		_ = store.Close()
	}
}
