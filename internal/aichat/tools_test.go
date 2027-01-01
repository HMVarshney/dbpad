package aichat

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestToolsEndWhenIdle(t *testing.T) {
	starts := 0
	tools := toolSession{idleLife: 100 * time.Millisecond, connect: func() (mcp.Transport, error) {
		starts++
		serverSide, clientSide := mcp.NewInMemoryTransports()
		_, err := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), serverSide, nil)
		return clientSide, err
	}}
	defer tools.close()
	use := func() (*mcp.ClientSession, func()) {
		t.Helper()
		session, release, err := tools.use(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return session, release
	}
	answers := func(session *mcp.ClientSession) bool {
		_, err := session.ListTools(context.Background(), nil)
		return err == nil
	}

	firstSession, releaseFirst := use()
	secondSession, releaseSecond := use()
	releaseFirst()
	time.Sleep(300 * time.Millisecond)
	if firstSession != secondSession || !answers(secondSession) {
		t.Fatal("ended while another chat was using it")
	}
	releaseSecond()
	if nextSession, releaseNext := use(); nextSession != firstSession {
		t.Error("a question soon after the last one started it again")
	} else {
		time.Sleep(300 * time.Millisecond) // the stopped timer must not end it
		if !answers(nextSession) {
			t.Error("ended during a question")
		}
		releaseNext()
	}
	time.Sleep(300 * time.Millisecond)
	if answers(firstSession) {
		t.Error("still running when idle")
	}
	restartedSession, releaseRestarted := use()
	defer releaseRestarted()
	if starts != 2 || !answers(restartedSession) {
		t.Errorf("%d starts", starts)
	}
}
