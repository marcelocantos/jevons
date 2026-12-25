package main

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// The probe sees another process recording from the Mac's microphone, and
// stops seeing it when it stops. It opens the microphone for a few seconds
// with a silent capture, and the live service on this Mac (if there is one)
// reads that as the owner dictating and pauses the pads meanwhile: it runs
// only when asked (JEVONS_MIC_TESTS=1), as the keychain tests do.
func TestProbeSeesAnotherAppRecording(t *testing.T) {
	if os.Getenv("JEVONS_MIC_TESTS") != "1" {
		t.Skip("opens the microphone: set JEVONS_MIC_TESTS=1")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg to open the microphone with")
	}
	if r, err := probeMacMic(); err != nil || r.Active {
		t.Skipf("the microphone is in use already (%v, %v)", r, err)
	}
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "avfoundation", "-i", ":0", "-t", "6", "-f", "null", "/dev/null")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var seen bool
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline) && !seen; time.Sleep(100 * time.Millisecond) {
		r, err := probeMacMic()
		if err != nil {
			t.Fatal(err)
		}
		seen = r.Active
		if seen {
			t.Logf("seen: %+v", r)
		}
	}
	if !seen {
		t.Fatal("another process was recording and the probe did not see it")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if r, _ := probeMacMic(); !r.Active {
			return
		}
	}
	t.Fatal("the probe still sees a recording after it stopped")
}
