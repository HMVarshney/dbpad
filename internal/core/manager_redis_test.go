package core

import (
	"context"
	"errors"
	"testing"
)

type fakeKeyValueSource struct{ KeyValueSource }

func (fakeKeyValueSource) Kind() Kind                 { return KindRedis }
func (fakeKeyValueSource) Capabilities() []Capability { return []Capability{CapabilityKeyValue} }
func (fakeKeyValueSource) Close() error               { return nil }

type fixedPassword struct{}

func (fixedPassword) Password(string) (string, error) { return "", nil }

func TestRedisDatabaseDefaultSharesOneSource(t *testing.T) {
	var openedDatabases []string
	opener := func(ctx context.Context, profile Profile, password string, databaseOverride string) (Source, error) {
		openedDatabases = append(openedDatabases, databaseOverride)
		return fakeKeyValueSource{}, nil
	}
	profile := Profile{ID: "r", Name: "R", Kind: KindRedis, Host: "h"}
	manager := NewManager(map[Kind]Opener{KindRedis: opener}, fixedPassword{}, func(profileID string) (Profile, bool) { return profile, profileID == "r" })
	defer manager.CloseAll()

	if _, err := manager.KeyValueSource(context.Background(), "r", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.KeyValueSource(context.Background(), "r", "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.KeyValueSource(context.Background(), "r", "5"); err != nil {
		t.Fatal(err)
	}
	if len(openedDatabases) != 2 || openedDatabases[0] != "0" || openedDatabases[1] != "5" {
		t.Fatalf(`"" and "0" must share one source, got opens %q`, openedDatabases)
	}
}

func TestKeyValueSourceRejectsOtherKinds(t *testing.T) {
	opener := func(context.Context, Profile, string, string) (Source, error) { return nonKeyValueSource{}, nil }
	profile := Profile{ID: "p", Name: "P", Kind: KindPostgres, Host: "h"}
	manager := NewManager(map[Kind]Opener{KindPostgres: opener}, fixedPassword{}, func(profileID string) (Profile, bool) { return profile, true })
	defer manager.CloseAll()
	if _, err := manager.KeyValueSource(context.Background(), "p", ""); !errors.Is(err, ErrKeyValueNotSupported) {
		t.Fatalf("got %v", err)
	}
}

type nonKeyValueSource struct{}

func (nonKeyValueSource) Kind() Kind                 { return KindPostgres }
func (nonKeyValueSource) Capabilities() []Capability { return nil }
func (nonKeyValueSource) Close() error               { return nil }
