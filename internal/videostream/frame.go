// Package videostream carries encoded frames from the native process to WebRTC.
package videostream

import (
	"encoding/binary"
	"fmt"
	"io"
)

// Both processes run on the same device. All times use CLOCK_MONOTONIC
// microseconds, never wall clock or the arrival time of the previous frame.
type Frame struct {
	Data        []byte
	CaptureUS   uint64 // zero when the driver does not supply a monotonic timestamp
	SubmittedUS uint64
	EncodedUS   uint64
	Generation  uint32
	Codec       int32
	MaxReencode int32 // actual SDK limit for this generation; -1 if unavailable
}

const MaxFrameSize = 1920 * 1080 * 2
const headerSize = 40

// The parent and its private native child run the same executable.
func WriteFrame(w io.Writer, f Frame) error {
	var h [headerSize]byte
	if len(f.Data) == 0 || len(f.Data) > MaxFrameSize {
		return fmt.Errorf("invalid encoded frame size %d", len(f.Data))
	}
	binary.LittleEndian.PutUint32(h[:], uint32(len(f.Data)))
	binary.LittleEndian.PutUint64(h[4:], f.CaptureUS)
	binary.LittleEndian.PutUint64(h[12:], f.SubmittedUS)
	binary.LittleEndian.PutUint64(h[20:], f.EncodedUS)
	binary.LittleEndian.PutUint32(h[28:], f.Generation)
	binary.LittleEndian.PutUint32(h[32:], uint32(f.Codec))
	binary.LittleEndian.PutUint32(h[36:], uint32(f.MaxReencode))
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	_, err := w.Write(f.Data)
	return err
}

// ReadFrame borrows buf until the caller reads the next frame.
func ReadFrame(r io.Reader, buf []byte) (Frame, error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return Frame{}, err
	}
	size := binary.LittleEndian.Uint32(h[:])
	if size == 0 || size > MaxFrameSize || int(size) > len(buf) {
		return Frame{}, fmt.Errorf("invalid encoded frame size %d", size)
	}
	f := Frame{
		Data:        buf[:size],
		CaptureUS:   binary.LittleEndian.Uint64(h[4:]),
		SubmittedUS: binary.LittleEndian.Uint64(h[12:]),
		EncodedUS:   binary.LittleEndian.Uint64(h[20:]),
		Generation:  binary.LittleEndian.Uint32(h[28:]),
		Codec:       int32(binary.LittleEndian.Uint32(h[32:])),
		MaxReencode: int32(binary.LittleEndian.Uint32(h[36:])),
	}
	_, err := io.ReadFull(r, f.Data)
	return f, err
}
