package airplay

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// captureCPUBudgetEnv gates the CPU budget measurement, which needs a live
// synthetic source at the receiver canvas for tens of seconds.
// scripts/measure-capture-cpu.sh sets it.
const captureCPUBudgetEnv = "DOUBLETAKE_MEASURE_CAPTURE_CPU"

const (
	captureCPURunSeconds = 20
	captureCPUSourceW    = 2560 // the desktop this box captures
	captureCPUSourceH    = 1440
)

// TestCapturePipelineCPUBudget measures the CPU cost of the shipped
// system-memory capture plan against the stage order it replaced, using the same
// live synthetic source, canvas, and NVENC settings for both.
func TestCapturePipelineCPUBudget(t *testing.T) {
	if os.Getenv(captureCPUBudgetEnv) == "" {
		t.Skipf("set %s=1 to measure capture CPU over %ds runs", captureCPUBudgetEnv, captureCPURunSeconds)
	}
	for _, element := range []string{
		"nvh265enc", "h265parse", "videoconvert", "videoflip", "videoscale", "videorate", "compositor",
	} {
		if !hasGstElement(element) {
			t.Skipf("GStreamer element %s is unavailable", element)
		}
	}

	cfg := CaptureConfig{
		VideoCodec: VideoCodecHEVC,
		HWAccel:    "nvenc",
		FPS:        captureFrameTestFPS,
		Bitrate:    12000,
		MaxWidth:   captureFrameTestWidth,
		MaxHeight:  captureFrameTestHeight,
	}
	encoder, err := selectGstEncoderWithProbe(cfg, hasGstElement, false)
	if err != nil {
		t.Skipf("no NVENC HEVC encoder: %v", err)
	}
	if encoder.name != "nvh265enc" {
		t.Skipf("expected nvh265enc, selected %s", encoder.name)
	}

	// A long num-buffers keeps the source alive for the whole measurement; each
	// run is bounded by its deadline instead.
	const buffers = 30 * 120
	variants := []struct {
		name string
		args []string
	}{
		{"before", previousSystemPipelineArgs(t, encoder, "18", captureCPUSourceW, captureCPUSourceH, buffers)},
		{"after", captureArgsForSyntheticSource(t, encoder, waylandPipelineSystemMemory, "18", captureCPUSourceW, captureCPUSourceH, buffers, true)},
	}
	if glWaylandCaptureEnabled() {
		for _, element := range glWaylandElements {
			if !hasGstElement(element) {
				t.Skipf("GStreamer element %s is unavailable", element)
			}
		}
		if os.Getenv("GST_GL_PLATFORM") == "" {
			t.Setenv("GST_GL_PLATFORM", "egl")
		}
		if os.Getenv("GST_GL_WINDOW") == "" {
			t.Setenv("GST_GL_WINDOW", "surfaceless")
		}
		variants = append(variants, struct {
			name string
			args []string
		}{"gl", captureArgsForSyntheticSource(t, encoder, waylandPipelineGLScale, "18", captureCPUSourceW, captureCPUSourceH, buffers, true)})
	}

	for _, variant := range variants {
		cpu, wall := measureCaptureCPU(t, variant.args)
		t.Logf("%-6s %.0f%% of one core (%.2fs CPU in %.1fs wall, %dx%d@%d)",
			variant.name, 100*cpu.Seconds()/wall.Seconds(), cpu.Seconds(), wall.Seconds(),
			captureFrameTestWidth, captureFrameTestHeight, captureFrameTestFPS)
	}
}

// previousSystemPipelineArgs rebuilds the system-memory stage order this change
// replaced: the encoder-format conversion ran after the aspect fit, so it
// repeated across the whole receiver canvas. Keeping it here makes the CPU
// comparison reproducible from the shipped tree.
func previousSystemPipelineArgs(t *testing.T, encoder encoderResult, pattern string, sourceWidth, sourceHeight, buffers int) []string {
	t.Helper()

	fps := captureFrameTestFPS
	args := []string{"--quiet", "videotestsrc", "num-buffers=" + strconv.Itoa(buffers), "pattern=" + pattern, "is-live=true"}
	args = appendGstStage(args, gstStage{fmt.Sprintf(
		"video/x-raw(ANY),format=BGRx,width=%d,height=%d,framerate=%d/1,pixel-aspect-ratio=1/1",
		sourceWidth, sourceHeight, fps)})
	args = appendGstStage(args, gstStage{"videoconvert"})
	args = appendGstStage(args, gstStage{"video/x-raw,format=" + systemMemoryStagingFormat(encoder.rawFormat)})
	args = appendGstStage(args, gstStage{"videoflip", "video-direction=auto"})
	for _, stage := range receiverScaleStages(captureFrameTestWidth, captureFrameTestHeight) {
		args = appendGstStage(args, stage)
	}
	args = appendGstStage(args, gstStage{"videoconvert"})
	args = appendGstStage(args, gstStage{"video/x-raw,format=" + encoder.rawFormat})
	for _, stage := range waylandLiveCadenceStages(encoder.rawFormat, captureFrameTestWidth, captureFrameTestHeight, fps) {
		args = appendGstStage(args, stage)
	}
	args = appendGstStage(args, lowLatencyVideoQueueStage())
	return appendGstVideoEncoding(args, encoder, false)
}

// measureCaptureCPU runs a live capture pipeline for a fixed wall time and
// returns the CPU time the gst-launch process consumed.
func measureCaptureCPU(t *testing.T, args []string) (cpu, wall time.Duration) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), captureCPURunSeconds*time.Second)
	defer cancel()
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer devNull.Close()

	start := time.Now()
	cmd := exec.CommandContext(ctx, "gst-launch-1.0", args...)
	// The encoded output is discarded; only its CPU cost matters here.
	cmd.Stdout = devNull
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		t.Fatalf("capture pipeline failed: %v", err)
	}
	wall = time.Since(start)
	if cmd.ProcessState == nil {
		t.Fatalf("capture pipeline left no process state")
	}
	return cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime(), wall
}
