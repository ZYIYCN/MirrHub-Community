package video

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

const maxEncodedFrameSize = 8 << 20

// EncodedFrame is one MediaCodec output buffer and its device presentation time.
type EncodedFrame struct {
	Data                []byte
	PTS                 int64
	CodecFlags          uint32
	HeaderReadDuration  time.Duration
	PayloadReadDuration time.Duration
}

// ReadEncodedFrames reads MirrHub's length-prefixed Android encoder records.
func ReadEncodedFrames(r io.Reader, emit func(EncodedFrame) error) error {
	var header [16]byte
	for {
		headerReadStarted := time.Now()
		n, err := io.ReadFull(r, header[:])
		headerReadDuration := time.Since(headerReadStarted)
		if errors.Is(err, io.EOF) && n == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		size := binary.BigEndian.Uint32(header[0:4])
		if size == 0 || size > maxEncodedFrameSize {
			return fmt.Errorf("invalid Android encoded frame size %d", size)
		}
		frame := EncodedFrame{
			Data:               make([]byte, int(size)),
			PTS:                int64(binary.BigEndian.Uint64(header[4:12])),
			CodecFlags:         binary.BigEndian.Uint32(header[12:16]),
			HeaderReadDuration: headerReadDuration,
		}
		payloadReadStarted := time.Now()
		if _, err := io.ReadFull(r, frame.Data); err != nil {
			return err
		}
		frame.PayloadReadDuration = time.Since(payloadReadStarted)
		if err := emit(frame); err != nil {
			return err
		}
	}
}
