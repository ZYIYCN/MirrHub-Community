package app

import (
	"log"
	"time"

	"github.com/mirrhub/mirrhub/internal/video"
)

type captureInputStats struct {
	windowStart    time.Time
	lastArrival    time.Time
	lastPTS        int64
	frames         uint64
	keyframes      uint64
	bytes          uint64
	arrivalGapMax  time.Duration
	ptsGapTotal    time.Duration
	ptsGapMax      time.Duration
	lateFrameGaps  uint64
	ptsRegressions uint64
}

func (source *captureSource) resetVideoInputStats() {
	source.videoStatsMu.Lock()
	source.videoStats = captureInputStats{}
	source.videoStatsMu.Unlock()
}

func (source *captureSource) recordEncodedFrame(frame video.EncodedFrame, receivedAt time.Time, maxFPS int, logger *log.Logger) {
	source.videoStatsMu.Lock()
	stats := &source.videoStats
	if stats.windowStart.IsZero() {
		stats.windowStart = receivedAt
	}
	previousPTS := stats.lastPTS
	arrivalGap := time.Duration(0)
	ptsGap := time.Duration(0)
	if !stats.lastArrival.IsZero() {
		arrivalGap = receivedAt.Sub(stats.lastArrival)
		if arrivalGap > stats.arrivalGapMax {
			stats.arrivalGapMax = arrivalGap
		}
	}
	if stats.lastPTS > 0 {
		if frame.PTS > stats.lastPTS {
			ptsGap = time.Duration(frame.PTS-stats.lastPTS) * time.Microsecond
			stats.ptsGapTotal += ptsGap
			if ptsGap > stats.ptsGapMax {
				stats.ptsGapMax = ptsGap
			}
			if maxFPS > 0 && ptsGap > time.Duration(float64(time.Second)/float64(maxFPS)*1.5) {
				stats.lateFrameGaps++
			}
		} else {
			stats.ptsRegressions++
		}
	}
	stats.lastArrival = receivedAt
	stats.lastPTS = frame.PTS
	stats.frames++
	stats.bytes += uint64(len(frame.Data))
	if frame.CodecFlags&1 != 0 {
		stats.keyframes++
	}
	duration := receivedAt.Sub(stats.windowStart)
	shouldReportWindow := duration >= time.Second
	var snapshot captureInputStats
	var keyframeRequests uint64
	if shouldReportWindow {
		snapshot = *stats
		stats.windowStart = receivedAt
		stats.frames = 0
		stats.keyframes = 0
		stats.bytes = 0
		stats.arrivalGapMax = 0
		stats.ptsGapTotal = 0
		stats.ptsGapMax = 0
		stats.lateFrameGaps = 0
		stats.ptsRegressions = 0
		keyframeRequests = source.keyframeRequests.Swap(0)
	}
	source.videoStatsMu.Unlock()

	if logger == nil {
		return
	}
	slowThreshold := 100 * time.Millisecond
	if maxFPS > 0 {
		if frameThreshold := 3 * time.Second / time.Duration(maxFPS); frameThreshold > slowThreshold {
			slowThreshold = frameThreshold
		}
	}
	if ptsGap > slowThreshold || arrivalGap > slowThreshold || frame.HeaderReadDuration > 50*time.Millisecond || frame.PayloadReadDuration > 50*time.Millisecond {
		logger.Printf("capture %s device=%s stage=adb-frame-read-delay arrival=%s gapMs=%d ptsUs=%d previousPtsUs=%d ptsGapMs=%d frameBytes=%d keyframe=%t headerReadMs=%.2f payloadReadMs=%.2f",
			source.id, source.serial, receivedAt.Format(time.RFC3339Nano), arrivalGap.Milliseconds(), frame.PTS,
			previousPTS, ptsGap.Milliseconds(), len(frame.Data), frame.CodecFlags&1 != 0,
			float64(frame.HeaderReadDuration.Microseconds())/1000, float64(frame.PayloadReadDuration.Microseconds())/1000)
	}
	if !shouldReportWindow {
		return
	}
	seconds := duration.Seconds()
	averagePTSGapMs := float64(0)
	if snapshot.frames > 1 {
		averagePTSGapMs = float64(snapshot.ptsGapTotal.Microseconds()) / float64(snapshot.frames-1) / 1000
	}
	logger.Printf("capture %s device=%s stage=adb-frame-input windowMs=%d frames=%d fps=%.1f keyframes=%d bytesPerSec=%d avgFrameBytes=%d ptsAvgGapMs=%.2f ptsMaxGapMs=%.2f ptsGapsOver1_5Frames=%d ptsRegressions=%d adbArrivalMaxGapMs=%.2f keyframeRequests=%d",
		source.id, source.serial, duration.Milliseconds(), snapshot.frames, float64(snapshot.frames)/seconds,
		snapshot.keyframes, uint64(float64(snapshot.bytes)/seconds), safeAverage(snapshot.bytes, snapshot.frames),
		averagePTSGapMs, snapshot.ptsGapMax.Seconds()*1000, snapshot.lateFrameGaps, snapshot.ptsRegressions,
		snapshot.arrivalGapMax.Seconds()*1000, keyframeRequests)
}

func safeAverage(total, count uint64) uint64 {
	if count == 0 {
		return 0
	}
	return total / count
}

type videoWriterWindow struct {
	frames         uint64
	keyframes      uint64
	bytes          uint64
	packets        uint64
	queueWaitCount uint64
	queueWaitTotal time.Duration
	queueWaitMax   time.Duration
	ptsGapCount    uint64
	ptsGapTotal    time.Duration
	ptsGapMax      time.Duration
	packetizeTotal time.Duration
	writeRTP       time.Duration
	writeRTPMax    time.Duration
	lastPTS        int64
}

func (current *session) logVideoWriterStats(service *Service, stats *videoWriterWindow) {
	current.videoQueueMu.Lock()
	overflowEvents := current.videoQueueOverflowEvents
	droppedFrames := current.videoQueueDroppedFrames
	awaitingKeyframeDrops := current.videoAwaitingKeyframeDrops
	resetDrops := current.videoQueueResetDrops
	highWater := current.videoQueueHighWater
	recoveries := current.videoKeyframeRecoveries
	keyframeWaitTotal := current.videoKeyframeWaitTotal
	keyframeWaitMax := current.videoKeyframeWaitMax
	keyframeWaitCurrent := time.Duration(0)
	if !current.videoKeyframeWaitStarted.IsZero() {
		keyframeWaitCurrent = time.Since(current.videoKeyframeWaitStarted)
	}
	current.videoQueueOverflowEvents = 0
	current.videoQueueDroppedFrames = 0
	current.videoAwaitingKeyframeDrops = 0
	current.videoQueueResetDrops = 0
	current.videoQueueHighWater = len(current.videoQueue)
	current.videoKeyframeRecoveries = 0
	current.videoKeyframeWaitTotal = 0
	current.videoKeyframeWaitMax = 0
	rtcpPLI := current.rtcpPLI
	rtcpFIR := current.rtcpFIR
	current.rtcpPLI = 0
	current.rtcpFIR = 0
	queueDepth := len(current.videoQueue)
	current.videoQueueMu.Unlock()

	if service.cfg.Logger != nil {
		seconds := 1.0
		averageQueueWaitMs := float64(0)
		averagePTSGapMs := float64(0)
		if stats.queueWaitCount > 0 {
			averageQueueWaitMs = float64(stats.queueWaitTotal.Microseconds()) / float64(stats.queueWaitCount) / 1000
		}
		if stats.ptsGapCount > 0 {
			averagePTSGapMs = float64(stats.ptsGapTotal.Microseconds()) / float64(stats.ptsGapCount) / 1000
		}
		service.cfg.Logger.Printf("session %s device=%s stage=rtp-writer windowMs=1000 frames=%d fps=%.1f keyframes=%d packets=%d bytes=%d avgFrameBytes=%d ptsAvgGapMs=%.2f ptsMaxGapMs=%.2f queueDepth=%d queueHighWater=%d queueCapacity=%d queueOverflowEvents=%d queueDroppedFrames=%d awaitingKeyframeDrops=%d resetDrops=%d keyframeRecoveries=%d keyframeWaitAvgMs=%.2f keyframeWaitMaxMs=%.2f keyframeWaitCurrentMs=%.2f pli=%d fir=%d queueWaitAvgMs=%.2f queueWaitMaxMs=%.2f packetizeAvgMs=%.2f writeRTPAvgMs=%.2f writeRTPMaxMs=%.2f",
			current.id, current.serial, stats.frames, float64(stats.frames)/seconds, stats.keyframes,
			stats.packets, stats.bytes, safeAverage(stats.bytes, stats.frames), averagePTSGapMs,
			stats.ptsGapMax.Seconds()*1000, queueDepth, highWater, cap(current.videoQueue), overflowEvents,
			droppedFrames, awaitingKeyframeDrops, resetDrops, recoveries,
			averageDurationMs(keyframeWaitTotal, recoveries), keyframeWaitMax.Seconds()*1000,
			keyframeWaitCurrent.Seconds()*1000, rtcpPLI, rtcpFIR, averageQueueWaitMs,
			stats.queueWaitMax.Seconds()*1000, averageDurationMs(stats.packetizeTotal, stats.frames),
			averageDurationMs(stats.writeRTP, stats.frames), stats.writeRTPMax.Seconds()*1000)
	}
	*stats = videoWriterWindow{}
}

func averageDurationMs(total time.Duration, count uint64) float64 {
	if count == 0 {
		return 0
	}
	return float64(total.Microseconds()) / float64(count) / 1000
}
