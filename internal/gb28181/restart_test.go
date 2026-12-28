package gb28181

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/require"

	"github.com/lalmax-pro/lalmax-nvr/internal/storage"
)

const restartDevice = "34020000001320000001"
const restartChannel = "34020000001320000002"

// Reopen the same deployment DB, but discard all in-memory state as SIGKILL would.
func restartOffers(t *testing.T, path string, reverse bool) []string {
	t.Helper()
	db, err := storage.New(path)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Init(context.Background()))
	api, _ := playDialogClient(t)
	api.store.db = db
	dev, _ := api.store.Load(restartDevice)
	other := "34020000001320000003"
	dev.Channels.Store(other, &Channel{ChannelID: other, device: dev})
	var got []string
	channels := []string{restartChannel, other}
	if reverse {
		channels[0], channels[1] = channels[1], channels[0]
	}
	for _, ch := range channels {
		_, err := api.Play(&PlayInput{DeviceID: restartDevice, ChannelID: ch})
		require.NoError(t, err)
		got = append(got, api.mediaEngine.(*stubMediaEngine).lastRTPReq.SSRC)
	}
	return got
}

func TestRestartSSRCIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nvr.db")
	first := restartOffers(t, path, false)
	second := restartOffers(t, path, true)
	t.Logf("first=%v restart=%v", first, second)
	seen := map[string]bool{"0200000001": true, "0200000002": true}
	for _, id := range append(first, second...) {
		require.Regexp(t, "^020000[0-9]{4}$", id)
		require.False(t, seen[id], "reused old SSRC %s", id)
		seen[id] = true
	}
}

func TestServerStopDrainsPlay(t *testing.T) {
	api, r := playDialogClient(t)
	_, err := api.Play(&PlayInput{DeviceID: restartDevice, ChannelID: restartChannel})
	require.NoError(t, err)
	srv := &Server{gb: api}
	srv.Stop()
	srv.Stop()
	count := 0
	for _, req := range r.Requests() {
		if req.Method == sip.BYE {
			count++
			require.Equal(t, r.Requests()[0].CallID().Value(), req.CallID().Value())
		}
	}
	require.Equal(t, 1, count, "missing or duplicate shutdown BYE")
	require.Equal(t, []string{"sess"}, api.mediaEngine.(*stubMediaEngine).stopped)
	require.False(t, api.streams.hasTrackedSession(restartDevice, restartChannel))
	_, err = api.Play(&PlayInput{DeviceID: restartDevice, ChannelID: restartChannel})
	require.Error(t, err)
}

func TestShutdownWithUnresponsivePeer(t *testing.T) {
	f := newCleanupFixture(t)
	finished := make(chan struct{})
	go func() {
		f.api.drainPlayDialogs(200 * time.Millisecond)
		f.api.stopCleanupWorkers()
		close(finished)
	}()
	tx := cleanupReceive(t, f.requests)
	require.Equal(t, sip.BYE, tx.request.Method)
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown waited for the peer's SIP timeout")
	}
	require.False(t, f.stream.dialogClosed.Load())
	require.Equal(t, []string{"receiver-A"}, f.media.stopped)
	require.False(t, f.api.streams.hasTrackedSession(f.stream.DeviceID, f.stream.ChannelID))
	require.Empty(t, f.requests)
}

func TestShutdownWaitsForInFlightInvite(t *testing.T) {
	api, requester := playDialogClient(t)
	started, release := make(chan struct{}), make(chan struct{})
	handler := requester.handler
	requester.handler = func(req *sip.Request) []*sip.Response {
		if req.Method == sip.INVITE {
			close(started)
			<-release
		}
		return handler(req)
	}
	playDone := make(chan error, 1)
	go func() {
		_, err := api.Play(&PlayInput{DeviceID: restartDevice, ChannelID: restartChannel})
		playDone <- err
	}()
	cleanupReceive(t, started)
	done := make(chan struct{})
	go func() { (&Server{gb: api}).Stop(); close(done) }()
	close(release)
	require.NoError(t, cleanupReceive(t, playDone))
	cleanupReceive(t, done)
	require.Equal(t, []string{"sess"}, api.mediaEngine.(*stubMediaEngine).stopped)
	_, err := api.Playback(&PlaybackInput{DeviceID: restartDevice, ChannelID: restartChannel})
	require.ErrorIs(t, err, context.Canceled)
}

type testSequence struct {
	*storage.DB
	next func() (int, error)
}

func (s testSequence) NextGB28181SSRC(context.Context) (int, error) { return s.next() }

func TestSSRCReserveFailureAndActiveSkip(t *testing.T) {
	api, requester := playDialogClient(t)
	failed := errors.New("sequence unavailable")
	api.store.db = testSequence{next: func() (int, error) { return 0, failed }}
	_, err := api.Play(&PlayInput{DeviceID: restartDevice, ChannelID: restartChannel})
	require.ErrorIs(t, err, failed)
	require.Zero(t, requester.Count())
	require.Zero(t, api.mediaEngine.(*stubMediaEngine).calls)
	api.streams.storeStream("other", &Streams{SSRC: "0200000001"})
	n := 0
	api.store.db = testSequence{next: func() (int, error) { n++; return n, nil }}
	id, err := api.nextPlaySSRC()
	require.NoError(t, err)
	require.Equal(t, "0200000002", id)
}

func TestShutdownJoinsExistingStop(t *testing.T) {
	f := newCleanupFixture(t)
	result := f.stop()
	tx := cleanupReceive(t, f.requests)
	finished := make(chan struct{})
	go func() {
		f.api.drainPlayDialogs(time.Second)
		f.api.stopCleanupWorkers()
		close(finished)
	}()
	require.Eventually(t, func() bool {
		f.api.playGate.RLock()
		defer f.api.playGate.RUnlock()
		return f.api.draining
	}, time.Second, time.Millisecond)
	tx.tx.responses <- sip.NewResponseFromRequest(tx.request, 200, "OK", nil)
	require.NoError(t, cleanupReceive(t, result))
	cleanupReceive(t, finished)
	require.Empty(t, f.requests)
	require.True(t, f.stream.dialogClosed.Load())
	require.Equal(t, []string{"receiver-A"}, f.media.stopped)
}
