package rtc

import (
	"bytes"
	"testing"

	"github.com/q191201771/lal/pkg/base"
	"github.com/q191201771/lal/pkg/remux"
	"github.com/q191201771/lalmax/gb28181/mpegps"
	"github.com/q191201771/lalmax/logic"
)

func TestGBHEVCMultiSliceReplay(t *testing.T) {
	for _, typ := range []byte{19, 20} {
		cache := logic.NewGopCache(1, 100)
		var header []byte
		rem := remux.NewAvPacket2RtmpRemuxer().WithOnRtmpMsg(func(msg base.RtmpMsg) {
			if msg.IsVideoKeySeqHeader() {
				header = bytes.Clone(msg.Payload)
			}
			cache.Feed(msg)
		})
		rem.WithOption(func(o *base.AvPacketStreamOption) { o.VideoFormat = base.AvPacketStreamVideoFormatAnnexb })
		d := mpegps.NewPsDemuxer()
		d.GroupHEVCSlices = true
		d.OnVideoNalu = func(b []byte, _ mpegps.PsStreamType, pts, dts uint64, continues bool) {
			rem.FeedAvPacket(base.AvPacket{PayloadType: base.AvPacketPtHevc, Payload: b, Timestamp: int64(dts), Pts: int64(pts), VideoAccessUnitContinues: continues})
		}
		mux := mpegps.NewPsMuxer()
		sid := mux.AddStream(mpegps.PsStreamH265)
		mux.OnPacket = func(b []byte, _ uint64) {
			if err := d.Input(b); err != nil {
				t.Fatal(err)
			}
		}
		var key []byte
		for _, n := range [][]byte{fixtureVPS, fixtureSPS, fixturePPS, {typ << 1, 1, 0x88, 0x80}, {typ << 1, 1, 0x23, 0x80}, {typ << 1, 1, 0x35, 0x80}} {
			key = append(key, 0, 0, 1)
			key = append(key, n...)
		}
		p := []byte{0, 0, 0, 1, 2, 1, 0x88, 0x80}
		for i, b := range [][]byte{key, p, p} {
			ts := 40 * uint64(i+1)
			if err := mux.Write(sid, b, ts, ts); err != nil {
				t.Fatal(err)
			}
		}
		gop := cache.GetGopDataAt(0)
		if len(gop) != 2 || !gop[0].IsVideoKeyNalu() || gop[1].IsVideoKeyNalu() {
			t.Fatalf("expected one complete key picture and one P picture, got %d messages", len(gop))
		}
		if header == nil {
			t.Fatal("missing HEVC config")
		}
		enc := NewPacker(PacketHEVC, header)
		packets, err := enc.Encode(gop[0])
		if err != nil {
			t.Fatal(err)
		}
		var got []byte
		for i, pkt := range packets {
			got = append(got, (pkt.Payload[0]>>1)&63)
			if pkt.Timestamp != 3600 || pkt.Marker != (i == len(packets)-1) {
				t.Fatalf("incorrect RTP boundary on packet %d", i)
			}
		}
		if !bytes.Equal(got, []byte{32, 33, 34, typ, typ, typ}) || packets[3].Payload[2]&128 == 0 {
			t.Fatalf("bad replay NALs: %v", got)
		}
	}
}
