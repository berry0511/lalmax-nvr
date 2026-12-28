package recorder

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lalmax-pro/lalmax-nvr/internal/storage"
	"github.com/q191201771/lal/pkg/base"
	"github.com/q191201771/lal/pkg/remux"
	"github.com/q191201771/lalmax/gb28181/mpegps"
	"github.com/stretchr/testify/require"
)

// A continuation slice published as a fresh IDR used to close the MP4
// after one sample. Exercise the real PS -> RTMP -> recorder boundary.
func TestGBHEVCMultiSliceRecording(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("requires ffmpeg")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	run := func(args ...string) []byte {
		t.Helper()
		out, err := exec.CommandContext(ctx, ff, args...).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return out
	}
	if !bytes.Contains(run("-hide_banner", "-encoders"), []byte("libx265 ")) {
		t.Skip("requires libx265")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "input.hevc")
	run("-v", "error", "-f", "lavfi", "-i", "testsrc2=size=384x256:rate=25", "-frames:v", "50",
		"-c:v", "libx265", "-preset", "ultrafast", "-g", "25", "-bf", "0", "-x265-params",
		"pools=2:wpp=1:frame-threads=1:slices=3:open-gop=0:repeat-headers=1:aud=1:info=0:log-level=error", src)
	data, err := os.ReadFile(src)
	require.NoError(t, err)
	aud := []byte{0, 0, 0, 1, 70, 1}
	frames := bytes.Split(data, aud)
	require.Len(t, frames, 51)
	store, err := storage.NewManager(dir)
	require.NoError(t, err)
	sink := make(recordingSink, 4)
	s := &recSession{db: sink, store: store, cameraID: "gb", streamID: "hevc", segDur: time.Hour}
	r := remux.NewAvPacket2RtmpRemuxer().WithOnRtmpMsg(func(m base.RtmpMsg) {
		if m.Header.MsgTypeId == base.RtmpTypeIdVideo && !m.IsVideoKeySeqHeader() {
			unit, ok := decodeUnit("h265", m)
			require.True(t, ok)
			require.Len(t, unit.nals, 3)
		}
		s.apply(m)
	})
	r.WithOption(func(o *base.AvPacketStreamOption) { o.VideoFormat = base.AvPacketStreamVideoFormatAnnexb })
	d := mpegps.NewPsDemuxer()
	d.GroupHEVCSlices = true
	d.OnVideoNalu = func(b []byte, _ mpegps.PsStreamType, pts, dts uint64, continues bool) {
		r.FeedAvPacket(base.AvPacket{PayloadType: base.AvPacketPtHevc, Payload: b, Timestamp: int64(dts), Pts: int64(pts), VideoAccessUnitContinues: continues})
	}
	mux := mpegps.NewPsMuxer()
	sid := mux.AddStream(mpegps.PsStreamH265)
	mux.OnPacket = func(b []byte, _ uint64) { require.NoError(t, d.Input(b)) }
	for i := 0; i <= 50; i++ { // Next PTS releases the final buffered picture.
		ts := uint64(40 * (i + 1))
		require.NoError(t, mux.Write(sid, append(bytes.Clone(aud), frames[1+i%50]...), ts, ts))
	}
	require.Equal(t, 50, s.frames)
	path := s.finalPath
	s.closeSegment()
	require.Len(t, sink, 1)
	rec := <-sink
	require.Equal(t, 50, rec.FrameCount)
	require.InDelta(t, 2, rec.Duration, 0.001)
	hashes := func(path string) []string {
		var result []string
		raw := run("-v", "error", "-xerror", "-i", path, "-map", "0:v:0", "-fps_mode", "passthrough", "-f", "framemd5", "-")
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "0,") {
				result = append(result, strings.TrimSpace(line[strings.LastIndexByte(line, ',')+1:]))
			}
		}
		return result
	}
	expected := hashes(src)
	require.Len(t, expected, 50)
	require.Equal(t, expected, hashes(path))
}
