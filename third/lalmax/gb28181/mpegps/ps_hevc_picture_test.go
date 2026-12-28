package mpegps

import (
	"bytes"
	"testing"
)

func TestHEVCPictureBoundaries(t *testing.T) {
	first := []byte{0, 0, 1, 0x26, 1, 0x88, 0x80}
	cont := []byte{0, 0, 0, 1, 0x26, 1, 0x23, 0x80}
	second := []byte{0, 0, 1, 0x26, 1, 0x82, 0x80}
	sei := []byte{0, 0, 1, 0x50, 1, 0x80}
	d := NewPsDemuxer()
	d.GroupHEVCSlices = true
	var got [][]byte
	d.OnVideoNalu = func(n []byte, _ PsStreamType, _, _ uint64, more bool) {
		if more {
			t.Fatal("each picture must end independently")
		}
		got = append(got, bytes.Clone(n))
	}
	s := newPsStream(0xe0, PsStreamH265)
	// An orphan and two pictures at the same PTS, then a suffix SEI.
	s.streamBuf = bytes.Join([][]byte{cont, first, cont, second, sei}, nil)
	d.emitVideoNALs(s)
	s.streamBuf = bytes.Join([][]byte{cont, {0, 0, 1, 0x26, 1}}, nil)
	d.emitVideoNALs(s)
	if len(got) != 3 || !bytes.Equal(got[0], append(bytes.Clone(first), cont...)) || !bytes.Equal(got[1], second) || !bytes.Equal(got[2], sei) {
		t.Fatalf("unexpected HEVC picture boundaries: %x", got)
	}
}
