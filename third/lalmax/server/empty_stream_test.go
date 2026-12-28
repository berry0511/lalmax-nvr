package server

import (
	"testing"

	"github.com/q191201771/lal/pkg/logic"
	"github.com/q191201771/lalmax/config"
)

type hookCapture struct {
	logic.ILalServer
	hook func(string, string, string) logic.ICustomizeHookSessionContext
}

func (c *hookCapture) WithOnHookSessionWithAppName(h func(string, string, string) logic.ICustomizeHookSessionContext) {
	c.hook = h
}

func TestEmptyStreamHookIsNil(t *testing.T) {
	capture := &hookCapture{}
	s := &LalMaxServer{lalsvr: capture, conf: &config.Config{}}
	s.initHookSession()
	if hook := capture.hook("camera", "session", ""); hook != nil {
		t.Fatalf("invalid stream should have no hook, got %T (%v)", hook, hook)
	}
}
