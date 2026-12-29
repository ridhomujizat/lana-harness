package orchestration

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestFreeRAMIsMeasured(t *testing.T) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		t.Skip(err)
	}
	percent, err := unix.SysctlUint32("kern.memorystatus_level")
	if err != nil {
		t.Skip(err)
	}
	got, want := (OSResourceSampler{}).Sample().AvailRAMMB, int64(total>>20)*int64(percent)/100
	// It moves a little between the two reads.
	if diff := got - want; got <= 0 || max(diff, -diff) > int64(total>>20)/10 {
		t.Fatalf("free RAM %d MB, the kernel says %d MB", got, want)
	}
}

func TestCPUShare(t *testing.T) {
	const head = "      cpu    load average\n us sy id   1m   5m   15m\n"
	for out, want := range map[string]float64{
		head + " 90  9  1  20.27 6.13 3.87\n 10 10 80  1 1 1\n 30 10 60  1 1 1\n": 0.3,
		head + " 90  9  1  20.27 6.13 3.87\n":                                     -1,
		head + "  5  2 93  1 1 1\n  1 20 30  1 1 1\n":                             -1,
		"iostat: error\n": -1,
	} {
		got, err := cpuShare(out)
		if want < 0 && err == nil || want >= 0 && (err != nil || got < want-0.001 || got > want+0.001) {
			t.Errorf("%q gives %v, %v", out, got, err)
		}
	}
}

// The real tool of this macOS version prints the format that Lana reads.
func TestCPUIsMeasuredHere(t *testing.T) {
	share, err := measureCPU(t.Context())
	if err != nil || share < 0 || share > 1 {
		t.Fatalf("%v, %v", share, err)
	}
}
