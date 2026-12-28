package remux_test

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/q191201771/lal/pkg/avc"
	"github.com/q191201771/lal/pkg/base"
	"github.com/q191201771/lal/pkg/hevc"
	"github.com/q191201771/lal/pkg/remux"
	"github.com/q191201771/lal/pkg/rtprtcp"
	"github.com/q191201771/lal/pkg/sdp"
)

func TestRTSPRefreshSameCodec(t *testing.T) {
	decode := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// VPS is identical for these two x265 encodes.
	vps := decode("40010c01ffff016000000300900000030000030099ba0240")
	small := decode("420101016000000300900000030000030099a003c0801107cb96e92930bc05a02000000300200000030321")
	large := decode("420101016000000300900000030000030099a001402005a165ba4a4c2f016808000003000800000300c840")
	for _, tc := range []struct {
		name                          string
		vps, sps, newSPS, pps, newPPS []byte
	}{
		{"HEVC", vps, small, large, decode("4401c0718312"), decode("4401c0718212")},
		{"AVC", nil, decode("67640032ad84010c20086100430802184010c200843b5014005ad370101014000003000400000300ca100002"),
			decode("6742c01eda0280bfe5c044000003000400000300c83c58ba80"), decode("68ee3cb0"), decode("68ce0fc8")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []sdp.LogicContext
			r := remux.NewRtmp2RtspRemuxer(func(ctx sdp.LogicContext) { got = append(got, ctx) }, func(rtprtcp.RtpPacket) {})
			r.FeedRtmpMsg(base.RtmpMsg{Header: base.RtmpHeader{MsgTypeId: base.RtmpTypeIdMetadata}, Payload: pcmAudioMetadata(t)})
			feed := func(payload []byte) {
				r.FeedRtmpMsg(base.RtmpMsg{Header: base.RtmpHeader{MsgTypeId: base.RtmpTypeIdVideo}, Payload: payload})
			}
			for i, step := range []struct{ sps, pps []byte }{
				{tc.sps, tc.pps}, {tc.newSPS, tc.pps}, {tc.newSPS, tc.newPPS}, {tc.sps, tc.pps},
			} {
				var header []byte
				var err error
				if tc.vps == nil {
					header, err = avc.BuildSeqHeaderFromSpsPps(step.sps, step.pps)
				} else {
					header, err = hevc.BuildSeqHeaderFromVpsSpsPps(tc.vps, step.sps, step.pps)
				}
				if err != nil {
					t.Fatal(err)
				}
				feed(header[:len(header)-1])
				if len(got) != i {
					t.Fatalf("truncated header replaced SDP at step %d", i)
				}
				feed(header)
				feed(bytes.Clone(header))
				if tc.vps != nil {
					feed(append([]byte{0x90, 'h', 'v', 'c', '1'}, header[5:]...))
				}
				if len(got) != i+1 {
					t.Fatalf("step %d: got %d SDP updates", i, len(got))
				}
				ctx := got[i]
				if !bytes.Equal(ctx.Sps, step.sps) || !bytes.Equal(ctx.Pps, step.pps) || !bytes.Equal(ctx.Vps, tc.vps) || ctx.GetAudioPayloadTypeBase() != base.AvPacketPtG711A {
					t.Fatalf("step %d: stale video config or changed audio", i)
				}
			}
		})
	}
}
