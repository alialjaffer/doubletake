package airplay

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// captureFrameVerifyEnv gates the frame verification below. It needs a hardware
// encoder plus ffmpeg, so it must never run as part of the normal test suite.
// scripts/verify-capture-frames.sh sets it.
const captureFrameVerifyEnv = "DOUBLETAKE_VERIFY_CAPTURE_FRAMES"

const (
	captureFrameTestWidth  = 3840
	captureFrameTestHeight = 2160
	captureFrameTestFPS    = 30
	captureFrameTestBytes  = 90 // three seconds at 30 fps
	captureFrameTestWait   = 20 * time.Second
	captureFrameDecodeAUs  = 10
	// compositor's live aggregation emits background frames before the first
	// source buffer reaches it. They are black on every capture change (not just
	// in this test), so the priming frames are skipped rather than asserted.
	captureFramePrimeFrames = 3
)

// captureFrame is one decoded luma plane of the canvas.
type captureFrame struct {
	width, height int
	luma          []byte
}

// TestCapturePipelineFrameVerification encodes known patterns through the
// capture pipelines this package ships, decodes the bitstream with ffmpeg, and
// asserts the luma values a correct BT.709 TV-range encode produces.
//
// A pipeline that merely starts and streams bytes proves nothing: NVENC fills
// any CBR target with black without complaining, which is how the GL capture
// path stayed "stable" while emitting black video. Only decoded pixels count.
func TestCapturePipelineFrameVerification(t *testing.T) {
	if os.Getenv(captureFrameVerifyEnv) == "" {
		t.Skipf("set %s=1 to encode, decode, and inspect real capture frames", captureFrameVerifyEnv)
	}
	for _, element := range []string{
		"nvh265enc", "h265parse", "videoconvert", "videoflip", "videoscale", "videorate", "compositor",
	} {
		if !hasGstElement(element) {
			t.Skipf("GStreamer element %s is unavailable", element)
		}
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required to decode the captured bitstream")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe is required to inspect the bitstream colorimetry")
	}
	encoder := captureTestEncoder(t)

	for _, plan := range []struct {
		name string
		mode waylandPipelineMode
	}{
		{"system", waylandPipelineSystemMemory},
		{"gl", waylandPipelineGLScale},
	} {
		plan := plan
		if plan.mode == waylandPipelineGLScale {
			if !glWaylandCaptureEnabled() {
				t.Logf("skipping the GL plan: set DOUBLETAKE_GL_CAPTURE=1 or run scripts/verify-capture-frames.sh --gl")
				continue
			}
			for _, element := range glWaylandElements {
				if !hasGstElement(element) {
					t.Skipf("GStreamer element %s is unavailable", element)
				}
			}
			// The verification runs headless, so pin a GL platform that has no
			// window. A real session keeps its own platform.
			if os.Getenv("GST_GL_PLATFORM") == "" {
				t.Setenv("GST_GL_PLATFORM", "egl")
			}
			if os.Getenv("GST_GL_WINDOW") == "" {
				t.Setenv("GST_GL_WINDOW", "surfaceless")
			}
		}

		// The portal delivers a packed RGB buffer at the desktop size; the canvas
		// is the receiver's 4K panel, so this also exercises the upscale.
		const sourceWidth, sourceHeight = 2560, 1440

		t.Run(plan.name+"/white", func(t *testing.T) {
			frames := encodeCapturePattern(t, ffmpeg, encoder, plan.mode, "white", sourceWidth, sourceHeight)
			checkCanvasColorimetry(t, ffprobe, frames.bitstream)
			for index, frame := range frames.frames {
				if low, high := lumaRange(frame.luma); low < 232 || high > 236 {
					t.Fatalf("frame %d of a white frame is not BT.709 white (want luma 235): %d..%d", index, low, high)
				}
			}
		})

		t.Run(plan.name+"/black", func(t *testing.T) {
			frames := encodeCapturePattern(t, ffmpeg, encoder, plan.mode, "black", sourceWidth, sourceHeight)
			for index, frame := range frames.frames {
				if low, high := lumaRange(frame.luma); low > 18 || high > 18 {
					t.Fatalf("frame %d of a black frame is not BT.709 black (want luma 16): %d..%d", index, low, high)
				}
			}
		})

		// A source with a different aspect ratio must be letterboxed, not
		// stretched: the bars are black and the picture keeps its shape. A 4:3
		// source into a 16:9 canvas is pillarboxed, so the bars run the full
		// height at both edges.
		t.Run(plan.name+"/letterbox", func(t *testing.T) {
			frames := encodeCapturePattern(t, ffmpeg, encoder, plan.mode, "white", 1440, 1080)
			for index, frame := range frames.frames {
				row := (frame.height / 2) * frame.width
				for _, column := range []int{0, frame.width - 1} {
					if bar := frame.luma[row+column]; bar > 18 {
						t.Fatalf("frame %d letterbox bar at column %d has luma %d, want black (16)", index, column, bar)
					}
				}
				center := frame.luma[row+frame.width/2]
				if center < 232 {
					t.Fatalf("frame %d picture centre luma = %d, want white (235)", index, center)
				}
			}
		})
	}
}

// captureTestEncoder selects the encoder the way production does, so the
// verified pipeline carries the shipped bitrate, GOP, and preset settings.
func captureTestEncoder(t *testing.T) encoderResult {
	t.Helper()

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
	return encoder
}

type encodedCapture struct {
	bitstream string
	frames    []captureFrame
}

// encodeCapturePattern runs a shipped capture pipeline with a videotestsrc
// source in place of the portal stream, then decodes the result.
func encodeCapturePattern(t *testing.T, ffmpeg string, encoder encoderResult, mode waylandPipelineMode, pattern string, sourceWidth, sourceHeight int) encodedCapture {
	t.Helper()

	args := captureArgsForSyntheticSource(t, encoder, mode, pattern, sourceWidth, sourceHeight, captureFrameTestBytes, false)
	t.Logf("capture pipeline: gst-launch-1.0 %s", strings.Join(args, " "))

	path := filepath.Join(t.TempDir(), "capture.h265")
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create bitstream: %v", err)
	}
	defer file.Close()

	ctx, cancel := context.WithTimeout(context.Background(), captureFrameTestWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gst-launch-1.0", args...)
	var stderr bytes.Buffer
	cmd.Stdout = file
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	closeErr := file.Close()
	// The live compositor keeps running after the source stops, so the timeout is
	// the expected exit. Anything else is a real pipeline failure.
	if runErr != nil && ctx.Err() == nil {
		t.Fatalf("capture pipeline: %v\n%s", runErr, stderr.String())
	}
	if closeErr != nil {
		t.Fatalf("close bitstream: %v", closeErr)
	}
	if output := stderr.String(); strings.Contains(output, "ERROR") || strings.Contains(output, "WARNING") {
		t.Fatalf("capture pipeline reported problems:\n%s", output)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat bitstream: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("capture pipeline produced no bitstream (encoder %s)", encoder.name)
	}

	return encodedCapture{
		bitstream: path,
		frames:    decodeCaptureFrames(t, ffmpeg, path, captureFrameTestWidth, captureFrameTestHeight),
	}
}

// captureArgsForSyntheticSource takes the argv of a shipped pipeline and swaps
// only its pipewiresrc stage for a synthetic source of the same shape. Every
// other element, caps string, and property is exactly what ships.
func captureArgsForSyntheticSource(t *testing.T, encoder encoderResult, mode waylandPipelineMode, pattern string, sourceWidth, sourceHeight, buffers int, live bool) []string {
	t.Helper()

	var shipped []string
	switch mode {
	case waylandPipelineGLScale:
		shipped = buildGLWaylandVideoPipeline(0, 0, captureFrameTestFPS, encoder, captureFrameTestWidth, captureFrameTestHeight, false)
	default:
		shipped = buildSystemWaylandVideoPipeline(0, 0, captureFrameTestFPS, encoder, captureFrameTestWidth, captureFrameTestHeight, false)
	}
	if len(shipped) < 3 || shipped[0] != "--quiet" || shipped[1] != "pipewiresrc" {
		t.Fatalf("unexpected capture pipeline prefix: %v", shipped)
	}
	sourceEnd := -1
	for i, token := range shipped {
		if token == "!" {
			sourceEnd = i
			break
		}
	}
	if sourceEnd < 0 {
		t.Fatalf("capture pipeline has no stages after its source: %v", shipped)
	}

	args := []string{
		"--quiet",
		"videotestsrc",
		"num-buffers=" + strconv.Itoa(buffers),
		"pattern=" + pattern,
		"is-live=" + strconv.FormatBool(live),
	}
	args = append(args, shipped[sourceEnd:]...)

	capsIndex := -1
	for i, token := range args {
		if token == "!" && i+1 < len(args) && strings.HasPrefix(args[i+1], "video/x-raw(ANY)") {
			capsIndex = i + 1
			break
		}
	}
	if capsIndex < 0 {
		t.Fatalf("capture pipeline lost its source caps stage: %v", args)
	}
	// Model the portal's packed RGB buffer at the desktop size while keeping the
	// pinned square pixels the shipped caps stage requests.
	args[capsIndex] = fmt.Sprintf(
		"video/x-raw(ANY),format=BGRx,width=%d,height=%d,framerate=%d/1,pixel-aspect-ratio=1/1",
		sourceWidth, sourceHeight, captureFrameTestFPS)
	return args
}

// decodeCaptureFrames decodes the bitstream and returns the luma plane of the
// frames that carry source content. compositor primes the canvas with background
// frames before the first source frame reaches it, so the priming frames are
// dropped here; everything after them must be correct.
func decodeCaptureFrames(t *testing.T, ffmpeg, path string, width, height int) []captureFrame {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), captureFrameTestWait)
	defer cancel()
	decoded, err := exec.CommandContext(ctx, ffmpeg, "-v", "error",
		"-i", path,
		"-frames:v", strconv.Itoa(captureFrameDecodeAUs),
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "-").Output()
	if err != nil {
		t.Fatalf("decode bitstream: %v", err)
	}
	size := width * height * 3 / 2
	count := len(decoded) / size
	if count <= captureFramePrimeFrames+2 {
		t.Fatalf("decoded %d frame(s) of %dx%d from %d bytes, need more than %d priming frames plus two", count, width, height, len(decoded), captureFramePrimeFrames)
	}
	frames := make([]captureFrame, 0, count-captureFramePrimeFrames)
	for index := captureFramePrimeFrames; index < count; index++ {
		plane := decoded[index*size : index*size+width*height]
		luma := make([]byte, len(plane))
		copy(luma, plane)
		frames = append(frames, captureFrame{width: width, height: height, luma: luma})
	}
	return frames
}

func checkCanvasColorimetry(t *testing.T, ffprobe, path string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), captureFrameTestWait)
	defer cancel()
	output, err := exec.CommandContext(ctx, ffprobe, "-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=color_range,color_space,color_transfer,color_primaries",
		"-of", "default=nw=1", path).Output()
	if err != nil {
		t.Fatalf("inspect bitstream: %v", err)
	}
	got := strings.TrimSpace(string(output))
	for _, want := range []string{"color_range=tv", "color_space=bt709", "color_transfer=bt709", "color_primaries=bt709"} {
		if !strings.Contains(got, want) {
			t.Fatalf("bitstream colorimetry %q is missing %q", strings.ReplaceAll(got, "\n", " "), want)
		}
	}
}

func lumaRange(samples []byte) (low, high int) {
	if len(samples) == 0 {
		return 0, 0
	}
	low, high = int(samples[0]), int(samples[0])
	for _, sample := range samples[1:] {
		if value := int(sample); value < low {
			low = value
		} else if value > high {
			high = value
		}
	}
	return low, high
}
