package rtmp

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/q191201771/lal/pkg/base"
)

type publishObserver struct {
	testServerSessionObserver
	count int
}

func (o *publishObserver) OnNewRtmpPubSession(*ServerSession) error {
	o.count++
	return nil
}

func TestPublishStreamNameStatus(t *testing.T) {
	for _, tc := range []struct {
		name, stream, level, code string
	}{
		{"empty", "", "error", "NetStream.Publish.BadName"},
		{"whitespace", " \t ", "error", "NetStream.Publish.BadName"},
		{"query-only", "?stream_key=private", "error", "NetStream.Publish.BadName"},
		{"valid", "camera?tag=1", "status", "NetStream.Publish.Start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, client := net.Pipe()
			defer client.Close()
			if err := client.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var observer publishObserver
			session := NewServerSession(&observer, server)
			done := make(chan error, 1)
			go func() { done <- session.RunLoop() }()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			var hs HandshakeClientSimple
			check(hs.WriteC0C1(client))
			check(hs.ReadS0S1(client))
			check(hs.ReadS2(client))
			check(hs.WriteC2(client))
			check(NewMessagePacker().writePublish(client, "live", tc.stream, Msid1))

			// Verify what a publisher actually receives before the session closes.
			gotStatus := errors.New("received status")
			var status ObjectPairArray
			err := NewChunkComposer().RunLoop(client, func(s *Stream) error {
				if s.header.MsgTypeId != base.RtmpTypeIdCommandMessageAmf0 || s.header.MsgStreamId != Msid1 {
					t.Fatalf("unexpected status header: %+v", s.header)
				}
				cmd, err := s.msg.readStringWithType()
				check(err)
				if cmd != "onStatus" {
					t.Fatalf("unexpected command %q", cmd)
				}
				_, err = s.msg.readNumberWithType()
				check(err)
				check(s.msg.readNull())
				status, err = s.msg.readObjectWithType()
				check(err)
				return gotStatus
			})
			if err != gotStatus {
				t.Fatalf("reading publish status: %v", err)
			}
			level, err := status.FindString("level")
			check(err)
			code, err := status.FindString("code")
			check(err)
			if level != tc.level || code != tc.code {
				t.Fatalf("got %s %s, want %s %s", level, code, tc.level, tc.code)
			}
			if tc.level == "error" {
				desc, err := status.FindString("description")
				check(err)
				if !strings.Contains(desc, "stream name") || strings.Contains(desc, "private") {
					t.Fatalf("unexpected description: %q", desc)
				}
				if _, err := client.Read(make([]byte, 1)); err != io.EOF {
					t.Fatalf("expected close after rejection, got %v", err)
				}
			}
			client.Close()
			select {
			case err := <-done:
				if tc.level == "error" {
					if err == nil || observer.count != 0 || session.sessionStat.BaseType() == base.SessionBaseTypePubStr {
						t.Fatalf("rejected publish reached media layer: err=%v, callbacks=%d", err, observer.count)
					}
				} else if observer.count != 1 || session.StreamName() != "camera" || session.RawQuery() != "tag=1" {
					t.Fatal("normal publish or its query was lost")
				}
			case <-time.After(4 * time.Second):
				t.Fatal("session did not exit")
			}
		})
	}
}
