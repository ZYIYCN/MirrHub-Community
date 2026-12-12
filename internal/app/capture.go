package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mirrhub/mirrhub/internal/adb"
	"github.com/mirrhub/mirrhub/internal/video"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

const audioFrameFlag = uint32(1 << 30)
const audioErrorFlag = uint32(1 << 29)

const (
	videoQueueCapacity     = 3
	audioQueueCapacity     = 4
	requestKeyframeCommand = 8
	keyframeRequestGap     = 250 * time.Millisecond
)

type sharedVideoFrame struct {
	data        []byte
	pts         int64
	keyframe    bool
	generation  uint64
	maxFPS      int
	arrivedAt   time.Time
	headerRead  time.Duration
	payloadRead time.Duration
}

// captureSource owns the single Android helper for a device. Browser sessions
// keep independent WebRTC peers and tracks, but share this encoded frame source.
type captureSource struct {
	id      string
	serial  string
	display adb.DisplayInfo
	quality DeviceSettings
	ctx     context.Context
	cancel  context.CancelFunc

	mu        sync.RWMutex
	status    string
	message   string
	viewers   map[string]*session
	started   sync.Once
	close     sync.Once
	restart   atomic.Bool
	processMu sync.Mutex
	process   *os.Process

	controlMu        sync.Mutex
	controlWriter    io.WriteCloser
	generation       atomic.Uint64
	keyframeMu       sync.Mutex
	keyframeAt       time.Time
	keyframeTimer    *time.Timer
	videoStatsMu     sync.Mutex
	videoStats       captureInputStats
	keyframeRequests atomic.Uint64
}

func newCaptureSource(id, serial string, display adb.DisplayInfo, quality DeviceSettings) *captureSource {
	ctx, cancel := context.WithCancel(context.Background())
	return &captureSource{
		id:      id,
		serial:  serial,
		display: display,
		quality: quality,
		ctx:     ctx,
		cancel:  cancel,
		status:  "connecting",
		viewers: make(map[string]*session),
	}
}

func (source *captureSource) addViewer(current *session) {
	source.mu.Lock()
	status, message := source.status, source.message
	source.viewers[current.id] = current
	source.mu.Unlock()
	current.mu.Lock()
	current.status = status
	current.message = message
	current.mu.Unlock()
}

func (source *captureSource) removeViewer(current *session) bool {
	source.mu.Lock()
	if source.viewers[current.id] == current {
		delete(source.viewers, current.id)
	}
	empty := len(source.viewers) == 0
	source.mu.Unlock()
	return empty
}

func (source *captureSource) viewersSnapshot() []*session {
	source.mu.RLock()
	viewers := make([]*session, 0, len(source.viewers))
	for _, current := range source.viewers {
		viewers = append(viewers, current)
	}
	source.mu.RUnlock()
	return viewers
}

func (source *captureSource) setStatus(status, message string) {
	source.mu.Lock()
	source.status = status
	source.message = message
	viewers := make([]*session, 0, len(source.viewers))
	for _, current := range source.viewers {
		viewers = append(viewers, current)
	}
	source.mu.Unlock()
	for _, current := range viewers {
		current.mu.Lock()
		current.status = status
		current.message = message
		current.mu.Unlock()
	}
}

func (source *captureSource) statusSnapshot() string {
	source.mu.RLock()
	defer source.mu.RUnlock()
	return source.status
}

func (source *captureSource) displaySnapshot() adb.DisplayInfo {
	source.mu.RLock()
	defer source.mu.RUnlock()
	return source.display
}

func (source *captureSource) setDisplay(display adb.DisplayInfo) {
	source.mu.Lock()
	source.display = display
	source.mu.Unlock()
}

func (source *captureSource) qualitySnapshot() DeviceSettings {
	source.mu.RLock()
	defer source.mu.RUnlock()
	return source.quality
}

func (source *captureSource) restartWith(quality DeviceSettings) {
	source.mu.Lock()
	source.quality = quality
	source.mu.Unlock()
	source.resetVideoPipelines()
	source.setStatus("reconnecting", "正在重建共享视频采集")
	source.restart.Store(true)
	source.processMu.Lock()
	if source.process != nil {
		_ = source.process.Kill()
	}
	source.processMu.Unlock()
}

func (source *captureSource) start(service *Service) {
	source.started.Do(func() { go service.streamSource(source) })
}

func (source *captureSource) stop() {
	source.close.Do(func() {
		source.keyframeMu.Lock()
		if source.keyframeTimer != nil {
			source.keyframeTimer.Stop()
			source.keyframeTimer = nil
		}
		source.keyframeMu.Unlock()
		source.cancel()
	})
}

func (source *captureSource) setControlWriter(writer io.WriteCloser) {
	source.controlMu.Lock()
	source.controlWriter = writer
	source.controlMu.Unlock()
	for _, current := range source.viewersSnapshot() {
		current.sendControlStatus("ready", "")
	}
}

func (source *captureSource) clearControlWriter(writer io.WriteCloser) {
	source.controlMu.Lock()
	if source.controlWriter == writer {
		source.controlWriter = nil
	}
	source.controlMu.Unlock()
}

func (source *captureSource) controlWriterReady() bool {
	source.controlMu.Lock()
	defer source.controlMu.Unlock()
	return source.controlWriter != nil
}

func (source *captureSource) writeControl(data []byte) error {
	source.controlMu.Lock()
	defer source.controlMu.Unlock()
	if source.controlWriter == nil {
		return fmt.Errorf("Android control channel is not ready")
	}
	_, err := source.controlWriter.Write(data)
	return err
}

func (source *captureSource) requestKeyframe() {
	if source.ctx.Err() != nil {
		return
	}
	source.keyframeMu.Lock()
	if source.keyframeTimer != nil {
		source.keyframeMu.Unlock()
		return
	}
	delay := keyframeRequestGap - time.Since(source.keyframeAt)
	if source.keyframeAt.IsZero() || delay <= 0 {
		source.keyframeAt = time.Now()
		source.keyframeMu.Unlock()
		source.sendKeyframeRequest()
		return
	}
	source.keyframeTimer = time.AfterFunc(delay, source.runScheduledKeyframeRequest)
	source.keyframeMu.Unlock()
}

func (source *captureSource) runScheduledKeyframeRequest() {
	source.keyframeMu.Lock()
	source.keyframeTimer = nil
	if source.ctx.Err() != nil {
		source.keyframeMu.Unlock()
		return
	}
	source.keyframeAt = time.Now()
	source.keyframeMu.Unlock()
	source.sendKeyframeRequest()
}

func (source *captureSource) sendKeyframeRequest() {
	if source.ctx.Err() != nil {
		return
	}
	if err := source.writeControl([]byte{controlCommand, requestKeyframeCommand}); err != nil {
		source.keyframeMu.Lock()
		source.keyframeAt = time.Time{}
		source.keyframeMu.Unlock()
	} else {
		source.keyframeRequests.Add(1)
	}
}

func (source *captureSource) sendControlResponse(flags uint32, data []byte) {
	for _, current := range source.viewersSnapshot() {
		current.sendControlResponse(flags, data)
	}
}

func (source *captureSource) broadcastAudioMode(enabled bool) {
	mode := "disabled"
	if enabled {
		mode = "enabled"
	}
	for _, current := range source.viewersSnapshot() {
		current.sendControlStatus("audio-mode", mode)
	}
}

func (source *captureSource) broadcastAudioError(message string) {
	for _, current := range source.viewersSnapshot() {
		current.sendControlStatus("audio-error", message)
	}
}

func (source *captureSource) resetVideoPipelines() {
	for _, current := range source.viewersSnapshot() {
		current.resetVideoPipeline()
	}
}

func (source *captureSource) broadcastVideo(frame *sharedVideoFrame) {
	needsKeyframe := false
	for _, current := range source.viewersSnapshot() {
		if current.enqueueVideo(frame) {
			needsKeyframe = true
		}
	}
	if needsKeyframe {
		source.requestKeyframe()
	}
}

func (source *captureSource) broadcastAudio(frame video.EncodedFrame) {
	message := make([]byte, 8+len(frame.Data))
	binary.BigEndian.PutUint64(message[:8], uint64(frame.PTS))
	copy(message[8:], frame.Data)
	for _, current := range source.viewersSnapshot() {
		current.enqueueAudio(message)
	}
}

func (current *session) activateVideoWriter(service *Service) {
	current.videoQueueMu.Lock()
	current.videoActive = true
	current.videoNeedsKeyframe = true
	current.videoQueueResetDrops += uint64(drainVideoQueue(current.videoQueue))
	if current.videoKeyframeWaitStarted.IsZero() {
		current.videoKeyframeWaitStarted = time.Now()
	}
	current.videoQueueMu.Unlock()
	current.videoWriterOnce.Do(func() { go current.runVideoWriter(service) })
}

func (current *session) resetVideoPipeline() {
	current.videoQueueMu.Lock()
	current.videoNeedsKeyframe = true
	current.videoQueueResetDrops += uint64(drainVideoQueue(current.videoQueue))
	if current.videoKeyframeWaitStarted.IsZero() {
		current.videoKeyframeWaitStarted = time.Now()
	}
	current.videoQueueMu.Unlock()
}

func drainVideoQueue(queue chan *sharedVideoFrame) int {
	drained := 0
	for {
		select {
		case <-queue:
			drained++
		default:
			return drained
		}
	}
}

// enqueueVideo never waits for a network writer. On overflow it discards the
// pending GOP for this viewer and resumes only from a new keyframe.
func (current *session) enqueueVideo(frame *sharedVideoFrame) bool {
	if current.ctx.Err() != nil {
		return false
	}
	current.videoQueueMu.Lock()
	defer current.videoQueueMu.Unlock()
	if !current.videoActive {
		return false
	}
	if current.videoNeedsKeyframe && !frame.keyframe {
		current.videoAwaitingKeyframeDrops++
		current.videoQueueDroppedFrames++
		return false
	}
	select {
	case current.videoQueue <- frame:
		if frame.keyframe {
			current.recordKeyframeRecoveryLocked(time.Now())
			current.videoNeedsKeyframe = false
		}
		if depth := len(current.videoQueue); depth > current.videoQueueHighWater {
			current.videoQueueHighWater = depth
		}
		return false
	default:
		queueDepthBeforeOverflow := len(current.videoQueue)
		dropped := drainVideoQueue(current.videoQueue)
		current.videoQueueOverflowEvents++
		current.videoQueueDroppedFrames += uint64(dropped)
		current.videoNeedsKeyframe = true
		if current.logger != nil {
			current.logger.Printf("session %s device=%s stage=video-queue-overflow at=%s ptsUs=%d frameBytes=%d keyframe=%t queueDepthBefore=%d queueCapacity=%d droppedFromQueue=%d",
				current.id, current.serial, time.Now().Format(time.RFC3339Nano), frame.pts, len(frame.data),
				frame.keyframe, queueDepthBeforeOverflow, cap(current.videoQueue), dropped)
		}
		if frame.keyframe {
			current.videoQueue <- frame
			current.recordKeyframeRecoveryLocked(time.Now())
			current.videoNeedsKeyframe = false
			if len(current.videoQueue) > current.videoQueueHighWater {
				current.videoQueueHighWater = len(current.videoQueue)
			}
			return false
		}
		current.videoQueueDroppedFrames++
		if current.videoKeyframeWaitStarted.IsZero() {
			current.videoKeyframeWaitStarted = time.Now()
		}
		return true
	}
}

func (current *session) recordKeyframeRecoveryLocked(now time.Time) {
	if current.videoKeyframeWaitStarted.IsZero() {
		return
	}
	wait := now.Sub(current.videoKeyframeWaitStarted)
	current.videoKeyframeRecoveries++
	current.videoKeyframeWaitTotal += wait
	if wait > current.videoKeyframeWaitMax {
		current.videoKeyframeWaitMax = wait
	}
	current.videoKeyframeWaitStarted = time.Time{}
}

func (current *session) runVideoWriter(service *Service) {
	packetizer := rtp.NewPacketizer(1200, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)
	var previousPTS int64
	var generation uint64
	stats := videoWriterWindow{}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-current.ctx.Done():
			return
		case <-ticker.C:
			current.logVideoWriterStats(service, &stats)
		case frame := <-current.videoQueue:
			if frame == nil {
				continue
			}
			if generation != 0 && generation != frame.generation {
				packetizer.SkipSamples(fallbackFrameTicks(frame.maxFPS))
				previousPTS = 0
			}
			generation = frame.generation
			dequeuedAt := time.Now()
			queueWait := time.Duration(0)
			if !frame.arrivedAt.IsZero() && dequeuedAt.After(frame.arrivedAt) {
				queueWait = dequeuedAt.Sub(frame.arrivedAt)
				stats.queueWaitTotal += queueWait
				stats.queueWaitCount++
				if queueWait > stats.queueWaitMax {
					stats.queueWaitMax = queueWait
				}
			}
			if stats.lastPTS > 0 && frame.pts > stats.lastPTS {
				ptsGap := time.Duration(frame.pts-stats.lastPTS) * time.Microsecond
				stats.ptsGapTotal += ptsGap
				stats.ptsGapCount++
				if ptsGap > stats.ptsGapMax {
					stats.ptsGapMax = ptsGap
				}
			}
			stats.lastPTS = frame.pts
			if previousPTS > 0 {
				deltaUS := int64(0)
				if frame.pts > previousPTS {
					deltaUS = frame.pts - previousPTS
				}
				packetizer.SkipSamples(ptsDeltaTicks(deltaUS, frame.maxFPS))
			}
			previousPTS = frame.pts
			packetizeStarted := time.Now()
			packets := packetizer.Packetize(frame.data, 0)
			packetizeDuration := time.Since(packetizeStarted)
			stats.packetizeTotal += packetizeDuration
			stats.frames++
			stats.bytes += uint64(len(frame.data))
			stats.packets += uint64(len(packets))
			if frame.keyframe {
				stats.keyframes++
			}
			writeStarted := time.Now()
			for _, packet := range packets {
				if err := current.track.WriteRTP(packet); err != nil {
					if current.ctx.Err() == nil && service.cfg.Logger != nil {
						service.cfg.Logger.Printf("session %s for device %s video writer failed: %v", current.id, current.serial, err)
					}
					service.closeSession(current)
					return
				}
			}
			writeDuration := time.Since(writeStarted)
			stats.writeRTP += writeDuration
			if writeDuration > stats.writeRTPMax {
				stats.writeRTPMax = writeDuration
			}
			if current.logger != nil && (queueWait >= 25*time.Millisecond || packetizeDuration >= 10*time.Millisecond || writeDuration >= 20*time.Millisecond) {
				current.logger.Printf("session %s device=%s stage=rtp-frame-delay at=%s ptsUs=%d frameBytes=%d keyframe=%t adbHeaderReadMs=%.2f adbPayloadReadMs=%.2f queueWaitMs=%.2f packetizeMs=%.2f writeRTPMs=%.2f queueDepthAfter=%d queueCapacity=%d",
					current.id, current.serial, time.Now().Format(time.RFC3339Nano), frame.pts, len(frame.data), frame.keyframe,
					float64(frame.headerRead.Microseconds())/1000, float64(frame.payloadRead.Microseconds())/1000,
					queueWait.Seconds()*1000, packetizeDuration.Seconds()*1000,
					writeDuration.Seconds()*1000, len(current.videoQueue), cap(current.videoQueue))
			}
		}
	}
}

func (current *session) readRTCP() {
	for current.ctx.Err() == nil {
		packets, _, err := current.rtpSender.ReadRTCP()
		if err != nil {
			return
		}
		for _, packet := range packets {
			switch packet.(type) {
			case *rtcp.PictureLossIndication:
				current.videoQueueMu.Lock()
				current.rtcpPLI++
				current.videoQueueMu.Unlock()
				if current.source != nil {
					current.source.requestKeyframe()
				}
			case *rtcp.FullIntraRequest:
				current.videoQueueMu.Lock()
				current.rtcpFIR++
				current.videoQueueMu.Unlock()
				if current.source != nil {
					current.source.requestKeyframe()
				}
			}
		}
	}
}

func (current *session) startAudioWriter() {
	current.audioWriterOnce.Do(func() { go current.runAudioWriter() })
}

func (current *session) enqueueAudio(message []byte) {
	if current.ctx.Err() != nil {
		return
	}
	select {
	case current.audioQueue <- message:
	default:
		for {
			select {
			case <-current.audioQueue:
			default:
				select {
				case current.audioQueue <- message:
				default:
				}
				return
			}
		}
	}
}

func (current *session) runAudioWriter() {
	for {
		select {
		case <-current.ctx.Done():
			return
		case message := <-current.audioQueue:
			current.mu.RLock()
			channel := current.audioData
			current.mu.RUnlock()
			if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen || channel.BufferedAmount() >= 16*1024 {
				continue
			}
			_ = channel.Send(message)
		}
	}
}

func (s *Service) streamSource(source *captureSource) {
	for source.ctx.Err() == nil {
		source.restart.Store(false)
		quality := source.qualitySnapshot()
		generation := source.generation.Add(1)
		source.resetVideoInputStats()
		source.resetVideoPipelines()
		if s.cfg.Logger != nil {
			s.cfg.Logger.Printf("capture %s for device %s starting MirrHub Android capture helper (max-size=%d, bitrate=%d, max-fps=%d)", source.id, source.serial, quality.MaxSize, quality.Bitrate, quality.MaxFPS)
		}
		adbSetupStarted := time.Now()
		cmd, connectControl, cleanupCapture, err := s.cfg.ADB.StartCapture(source.ctx, source.serial, source.id, source.displaySnapshot(), quality.MaxSize, quality.Bitrate, quality.MaxFPS, quality.AudioEnabled, func(stage string, duration time.Duration) {
			if s.cfg.Logger != nil {
				s.cfg.Logger.Printf("capture %s device=%s stage=%s durationMs=%d", source.id, source.serial, stage, duration.Milliseconds())
			}
		})
		if err != nil {
			if s.cfg.Logger != nil {
				s.cfg.Logger.Printf("capture %s device=%s stage=adb-helper-setup durationMs=%d error=%q", source.id, source.serial, time.Since(adbSetupStarted).Milliseconds(), err)
			}
			s.failCapture(source, err)
			return
		}
		if s.cfg.Logger != nil {
			s.cfg.Logger.Printf("capture %s device=%s stage=adb-helper-setup durationMs=%d", source.id, source.serial, time.Since(adbSetupStarted).Milliseconds())
		}
		cleanupDone := false
		cleanup := func() {
			if !cleanupDone {
				cleanupCapture()
				cleanupDone = true
			}
		}
		var captureStderr bytes.Buffer
		cmd.Stderr = &captureStderr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			cleanup()
			s.failCapture(source, err)
			return
		}
		source.processMu.Lock()
		err = cmd.Start()
		helperStartedAt := time.Now()
		if err == nil {
			source.process = cmd.Process
			if source.restart.Load() {
				_ = source.process.Kill()
			}
		}
		source.processMu.Unlock()
		if err != nil {
			cleanup()
			s.failCapture(source, fmt.Errorf("could not start Android capture helper: %w", err))
			return
		}
		if s.cfg.Logger != nil {
			s.cfg.Logger.Printf("capture %s for device %s helper process started; waiting for Android control channel", source.id, source.serial)
		}
		controlWriter, err := connectControl(source.ctx)
		if err != nil {
			if s.cfg.Logger != nil {
				s.cfg.Logger.Printf("capture %s for device %s control channel connection failed: %v", source.id, source.serial, err)
			}
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			cleanup()
			s.failCapture(source, err)
			return
		}
		if s.cfg.Logger != nil {
			s.cfg.Logger.Printf("capture %s device=%s stage=android-control-connect durationMs=%d", source.id, source.serial, time.Since(helperStartedAt).Milliseconds())
			s.cfg.Logger.Printf("capture %s for device %s Android control channel connected", source.id, source.serial)
		}
		var orientationRestart atomic.Bool
		firstFrameObserved := false
		source.setControlWriter(controlWriter)
		source.broadcastAudioMode(quality.AudioEnabled)
		s.attachAISessionToCapture(source)
		streamErr := video.ReadEncodedFrames(stdout, func(frame video.EncodedFrame) error {
			if source.ctx.Err() != nil {
				return source.ctx.Err()
			}
			if frame.CodecFlags&controlResponseFlag != 0 {
				if frame.CodecFlags&^controlResponseFlag == controlResponseDisplayChanged {
					orientationRestart.Store(true)
					source.resetVideoPipelines()
					source.setStatus("reconnecting", "检测到手机屏幕方向变化，正在调整实时画面")
					if cmd.Process != nil {
						_ = cmd.Process.Kill()
					}
					return nil
				}
				s.recordAIControlResponse(source.serial, frame.CodecFlags, frame.Data)
				source.sendControlResponse(frame.CodecFlags, frame.Data)
				return nil
			}
			if frame.CodecFlags&audioFrameFlag != 0 {
				source.broadcastAudio(frame)
				return nil
			}
			if frame.CodecFlags&audioErrorFlag != 0 {
				message := strings.TrimSpace(string(frame.Data))
				source.broadcastAudioError(message)
				if s.cfg.Logger != nil {
					s.cfg.Logger.Printf("capture %s for device %s audio unavailable: %s", source.id, source.serial, message)
				}
				return nil
			}
			frameReceivedAt := time.Now()
			source.recordEncodedFrame(frame, frameReceivedAt, quality.MaxFPS, s.cfg.Logger)
			if !firstFrameObserved {
				firstFrameObserved = true
				if s.cfg.Logger != nil {
					s.cfg.Logger.Printf("capture %s device=%s stage=first-frame-after-helper durationMs=%d ptsUs=%d frameBytes=%d keyframe=%t", source.id, source.serial, time.Since(helperStartedAt).Milliseconds(), frame.PTS, len(frame.Data), frame.CodecFlags&1 != 0)
				}
			}
			source.broadcastVideo(&sharedVideoFrame{
				data: frame.Data, pts: frame.PTS, keyframe: frame.CodecFlags&1 != 0,
				generation: generation, maxFPS: quality.MaxFPS, arrivedAt: frameReceivedAt,
				headerRead: frame.HeaderReadDuration, payloadRead: frame.PayloadReadDuration,
			})
			if source.statusSnapshot() != "streaming" {
				source.setStatus("streaming", "")
				if s.cfg.Logger != nil {
					s.cfg.Logger.Printf("capture %s for device %s received first video frame", source.id, source.serial)
				}
			}
			return nil
		})
		if streamErr != nil {
			_ = controlWriter.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}
		waitErr := cmd.Wait()
		source.processMu.Lock()
		if source.process == cmd.Process {
			source.process = nil
		}
		source.processMu.Unlock()
		source.clearControlWriter(controlWriter)
		_ = controlWriter.Close()
		remoteDiagnostics := s.cfg.ADB.CaptureDiagnostics(context.Background(), source.serial, source.id)
		localDiagnostics := strings.TrimSpace(captureStderr.String())
		diagnostics := strings.TrimSpace(strings.Join([]string{remoteDiagnostics, localDiagnostics}, "\n"))
		cleanup()
		if s.cfg.Logger != nil && diagnostics != "" {
			s.cfg.Logger.Printf("capture %s Android capture helper diagnostics:\n%s", source.id, diagnostics)
		}
		if source.ctx.Err() != nil {
			return
		}
		if orientationRestart.Load() {
			display, displayErr := s.captureDisplay(source.ctx, source.serial, true)
			if displayErr != nil {
				s.failCapture(source, fmt.Errorf("could not refresh Android display configuration after rotation: %w", displayErr))
				return
			}
			source.setDisplay(display)
			continue
		}
		if source.restart.Swap(false) {
			continue
		}
		if streamErr != nil && !errors.Is(streamErr, context.Canceled) {
			if diagnostics != "" {
				streamErr = fmt.Errorf("%w; Android capture helper stderr: %s", streamErr, diagnostics)
			}
			s.failCapture(source, fmt.Errorf("could not read Android H.264 stream: %w", streamErr))
			return
		}
		if source.statusSnapshot() != "streaming" {
			if waitErr == nil {
				waitErr = errors.New("Android capture helper exited before producing a video frame")
			} else {
				waitErr = fmt.Errorf("Android capture helper exited before producing a video frame: %w", waitErr)
			}
			if diagnostics != "" {
				waitErr = fmt.Errorf("%w; capture helper stderr: %s", waitErr, diagnostics)
			}
			s.failCapture(source, fmt.Errorf("Android capture helper failed: %w", waitErr))
			return
		}
		select {
		case <-source.ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (s *Service) failCapture(source *captureSource, err error) {
	source.setStatus("error", err.Error())
	if s.cfg.Logger != nil {
		s.cfg.Logger.Printf("capture %s for device %s failed: %v", source.id, source.serial, err)
	}
	source.stop()
	s.mu.Lock()
	if s.captures[source.serial] == source {
		delete(s.captures, source.serial)
	}
	s.mu.Unlock()
	for _, current := range source.viewersSnapshot() {
		_ = current.peer.Close()
	}
}
